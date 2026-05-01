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

func TestPutStoresBlobByDigest(t *testing.T) {
	store, casDir := openTestStore(t)
	digest := mustDigest(t, "hello")

	info, err := store.Put(digest, strings.NewReader("hello"))

	require.NoError(t, err)
	assert.Equal(t, digest, info.Digest)
	assert.Equal(t, int64(len("hello")), info.Size)
	assert.Equal(t, filepath.Join(AlgorithmSHA256, digest.Shard(), digest.String()), info.RelativePath)
	assert.Equal(t, "hello", readBlob(t, filepath.Join(casDir, info.RelativePath)))
	assertFileMode(t, filepath.Join(casDir, info.RelativePath), filePerm)
}

func TestPutIsIdempotentForExistingMatchingBlob(t *testing.T) {
	store, casDir := openTestStore(t)
	digest := mustDigest(t, "hello")

	first, err := store.Put(digest, strings.NewReader("hello"))
	require.NoError(t, err)
	second, err := store.Put(digest, strings.NewReader("hello"))

	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Equal(t, "hello", readBlob(t, filepath.Join(casDir, first.RelativePath)))
}

func TestPutRejectsDigestMismatch(t *testing.T) {
	store, _ := openTestStore(t)
	digest := mustDigest(t, "hello")

	info, err := store.Put(digest, strings.NewReader("goodbye"))

	require.Error(t, err)
	assert.Empty(t, info)
	assert.Contains(t, err.Error(), "digest mismatch")
}

func TestPutRejectsExistingCorruptBlob(t *testing.T) {
	store, casDir := openTestStore(t)
	digest := mustDigest(t, "hello")
	relativePath, err := BlobPath(digest)
	require.NoError(t, err)
	absolutePath := filepath.Join(casDir, relativePath)
	require.NoError(t, os.MkdirAll(filepath.Dir(absolutePath), directoryPerm))
	require.NoError(t, os.WriteFile(absolutePath, []byte("corrupt"), filePerm))

	info, err := store.Put(digest, strings.NewReader("hello"))

	require.Error(t, err)
	assert.Empty(t, info)
	assert.Contains(t, err.Error(), "existing cas blob")
	assert.Equal(t, "corrupt", readBlob(t, absolutePath))
}

func TestPromoteMovesStagedFileIntoCAS(t *testing.T) {
	store, casDir := openTestStore(t)
	sourcePath := filepath.Join(t.TempDir(), "staged-blob")
	require.NoError(t, os.WriteFile(sourcePath, []byte("promote me"), filePerm))
	digest := mustDigest(t, "promote me")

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
