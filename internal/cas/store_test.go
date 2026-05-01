package cas

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSHA256Digest(t *testing.T) {
	validDigest := digestFor("hello")

	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{
			name:  "valid lowercase digest",
			value: validDigest,
		},
		{
			name:    "uppercase digest",
			value:   strings.ToUpper(validDigest),
			wantErr: true,
		},
		{
			name:    "short digest",
			value:   validDigest[:len(validDigest)-1],
			wantErr: true,
		},
		{
			name:    "non-hex digest",
			value:   strings.Repeat("z", digestHexLength),
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			digest, err := ParseSHA256Digest(test.value)

			if test.wantErr {
				require.Error(t, err)
				assert.True(t, IsInvalidDigest(err))
				assert.Empty(t, digest)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, Digest(test.value), digest)
		})
	}
}

func TestBlobPathReturnsShardedPath(t *testing.T) {
	digest := mustDigest(t, "hello")

	path, err := BlobPath(digest)

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(AlgorithmSHA256, digest.String()[:2], digest.String()), path)
	assert.Equal(t, digest.String()[:2], digest.Shard())
}

func TestPromoteStoresBlobByDigest(t *testing.T) {
	store, casDir := openTestStore(t)
	sourcePath, digest := stagedBlob(t, "hello")

	info, err := store.Promote(sourcePath, digest)

	require.NoError(t, err)
	assert.NoFileExists(t, sourcePath)
	assert.Equal(t, digest, info.Digest)
	assert.Equal(t, int64(len("hello")), info.Size)
	assert.Equal(t, filepath.Join(AlgorithmSHA256, digest.Shard(), digest.String()), info.RelativePath)
	assert.Equal(t, "hello", readBlob(t, filepath.Join(casDir, info.RelativePath)))
	assertFileMode(t, filepath.Join(casDir, info.RelativePath), filePerm)
}

func TestPromoteIsIdempotentForExistingMatchingBlob(t *testing.T) {
	store, casDir := openTestStore(t)
	firstSourcePath, digest := stagedBlob(t, "hello")

	first, err := store.Promote(firstSourcePath, digest)
	require.NoError(t, err)
	secondSourcePath, secondDigest := stagedBlob(t, "hello")
	second, err := store.Promote(secondSourcePath, secondDigest)

	require.NoError(t, err)
	assert.NoFileExists(t, firstSourcePath)
	assert.NoFileExists(t, secondSourcePath)
	assert.Equal(t, first, second)
	assert.Equal(t, "hello", readBlob(t, filepath.Join(casDir, first.RelativePath)))
}

func TestPromoteRejectsDigestMismatch(t *testing.T) {
	store, _ := openTestStore(t)
	sourcePath, _ := stagedBlob(t, "goodbye")
	digest := mustDigest(t, "hello")

	info, err := store.Promote(sourcePath, digest)

	require.Error(t, err)
	assert.Empty(t, info)
	assert.Contains(t, err.Error(), "digest mismatch")
	assert.FileExists(t, sourcePath)
}

func TestPromoteRejectsExistingCorruptBlob(t *testing.T) {
	store, casDir := openTestStore(t)
	sourcePath, digest := stagedBlob(t, "hello")
	relativePath, err := BlobPath(digest)
	require.NoError(t, err)
	absolutePath := filepath.Join(casDir, relativePath)
	require.NoError(t, os.MkdirAll(filepath.Dir(absolutePath), directoryPerm))
	require.NoError(t, os.WriteFile(absolutePath, []byte("corrupt"), filePerm))

	info, err := store.Promote(sourcePath, digest)

	require.Error(t, err)
	assert.Empty(t, info)
	assert.Contains(t, err.Error(), "existing cas blob")
	assert.FileExists(t, sourcePath)
	assert.Equal(t, "corrupt", readBlob(t, absolutePath))
}

func TestPromoteMovesStagedFileIntoCAS(t *testing.T) {
	store, casDir := openTestStore(t)
	sourcePath, digest := stagedBlob(t, "promote me")

	info, err := store.Promote(sourcePath, digest)

	require.NoError(t, err)
	assert.NoFileExists(t, sourcePath)
	assert.Equal(t, "promote me", readBlob(t, filepath.Join(casDir, info.RelativePath)))
	assertFileMode(t, filepath.Join(casDir, info.RelativePath), filePerm)
}

func TestPromoteRejectsNonRegularSource(t *testing.T) {
	store, _ := openTestStore(t)
	sourcePath := filepath.Join(t.TempDir(), "not-a-file")
	require.NoError(t, os.Mkdir(sourcePath, directoryPerm))
	digest := mustDigest(t, "hello")

	info, err := store.Promote(sourcePath, digest)

	require.Error(t, err)
	assert.Empty(t, info)
	assert.True(t, IsNonRegular(err))
}

func TestPromoteRejectsStagedSymlink(t *testing.T) {
	store, _ := openTestStore(t)
	stageDir := t.TempDir()
	target := filepath.Join(stageDir, "real-blob")
	require.NoError(t, os.WriteFile(target, []byte("hello"), filePerm))
	sourcePath := filepath.Join(stageDir, "staged-link")
	require.NoError(t, os.Symlink(target, sourcePath))
	digest := mustDigest(t, "hello")

	info, err := store.Promote(sourcePath, digest)

	require.Error(t, err)
	assert.Empty(t, info)
	assert.True(t, IsNonRegular(err))
	assert.FileExists(t, target)
}

func TestPromoteCreatesShardDirectoryWithRestrictedMode(t *testing.T) {
	store, casDir := openTestStore(t)
	sourcePath, digest := stagedBlob(t, "hello")

	_, err := store.Promote(sourcePath, digest)

	require.NoError(t, err)
	shardPath := filepath.Join(casDir, AlgorithmSHA256, digest.Shard())
	assertFileMode(t, shardPath, directoryPerm)
}

func TestOpenBlobReturnsNotFoundForMissingBlob(t *testing.T) {
	store, _ := openTestStore(t)
	digest := mustDigest(t, "missing")

	file, err := store.OpenBlob(digest)

	require.Error(t, err)
	assert.Nil(t, file)
	assert.True(t, IsNotFound(err))
}

func TestOpenBlobRejectsNonRegularBlobPath(t *testing.T) {
	store, casDir := openTestStore(t)
	digest := mustDigest(t, "hello")
	relativePath, err := BlobPath(digest)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(casDir, relativePath), directoryPerm))

	file, err := store.OpenBlob(digest)

	require.Error(t, err)
	assert.Nil(t, file)
	assert.True(t, IsNonRegular(err))
}

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()

	casDir := filepath.Join(t.TempDir(), "cas")
	store, err := Open(Config{Dir: casDir})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return store, casDir
}

func mustDigest(t *testing.T, content string) Digest {
	t.Helper()

	digest, err := ParseSHA256Digest(digestFor(content))
	require.NoError(t, err)

	return digest
}

func stagedBlob(t *testing.T, content string) (string, Digest) {
	t.Helper()

	sourcePath := filepath.Join(t.TempDir(), "staged-blob")
	require.NoError(t, os.WriteFile(sourcePath, []byte(content), filePerm))

	return sourcePath, mustDigest(t, content)
}

func digestFor(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func readBlob(t *testing.T, path string) string {
	t.Helper()

	body, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(body)
}

func assertFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, want, info.Mode().Perm())
}
