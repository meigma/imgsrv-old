package cas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"
)

type storeFixture struct {
	store    Store
	casDir   string
	writeRaw func(t *testing.T, digest Digest, content string)
}

type storeFactory struct {
	name string
	open func(t *testing.T) *storeFixture
}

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

	blobPath, err := BlobPath(digest)

	require.NoError(t, err)
	assert.Equal(t, path.Join(AlgorithmSHA256, digest.String()[:2], digest.String()), blobPath)
	assert.Equal(t, digest.String()[:2], digest.Shard())
}

func TestStoreContract(t *testing.T) {
	for _, factory := range []storeFactory{
		{name: "memblob", open: openBlobStoreFixture},
		{name: "local", open: openLocalStoreFixture},
	} {
		t.Run(factory.name, func(t *testing.T) {
			t.Run("promote stores blob by digest", func(t *testing.T) {
				fixture := factory.open(t)
				sourcePath, digest := stagedBlob(t, "hello")

				info, err := fixture.store.Promote(context.Background(), sourcePath, digest)

				require.NoError(t, err)
				assert.NoFileExists(t, sourcePath)
				assert.Equal(t, digest, info.Digest)
				assert.Equal(t, int64(len("hello")), info.Size)
				assert.Equal(t, path.Join(AlgorithmSHA256, digest.Shard(), digest.String()), info.RelativePath)
				assert.Equal(t, "hello", readStoredBlob(t, fixture.store, digest))
			})

			t.Run("promote is idempotent for existing matching blob", func(t *testing.T) {
				fixture := factory.open(t)
				firstSourcePath, digest := stagedBlob(t, "hello")

				first, err := fixture.store.Promote(context.Background(), firstSourcePath, digest)
				require.NoError(t, err)
				secondSourcePath, secondDigest := stagedBlob(t, "hello")
				second, err := fixture.store.Promote(context.Background(), secondSourcePath, secondDigest)

				require.NoError(t, err)
				assert.NoFileExists(t, firstSourcePath)
				assert.NoFileExists(t, secondSourcePath)
				assert.Equal(t, first, second)
				assert.Equal(t, "hello", readStoredBlob(t, fixture.store, digest))
			})

			t.Run("promote rejects digest mismatch", func(t *testing.T) {
				fixture := factory.open(t)
				sourcePath, _ := stagedBlob(t, "goodbye")
				digest := mustDigest(t, "hello")

				info, err := fixture.store.Promote(context.Background(), sourcePath, digest)

				require.Error(t, err)
				assert.Empty(t, info)
				assert.Contains(t, err.Error(), "digest mismatch")
				assert.FileExists(t, sourcePath)
			})

			t.Run("promote rejects existing corrupt blob", func(t *testing.T) {
				fixture := factory.open(t)
				sourcePath, digest := stagedBlob(t, "hello")
				fixture.writeRaw(t, digest, "corrupt")

				info, err := fixture.store.Promote(context.Background(), sourcePath, digest)

				require.Error(t, err)
				assert.Empty(t, info)
				assert.Contains(t, err.Error(), "existing cas blob")
				assert.FileExists(t, sourcePath)
				assert.Equal(t, "corrupt", readStoredBlob(t, fixture.store, digest))
			})

			t.Run("promote rejects missing source", func(t *testing.T) {
				fixture := factory.open(t)
				sourcePath := filepath.Join(t.TempDir(), "missing-blob")
				digest := mustDigest(t, "hello")

				info, err := fixture.store.Promote(context.Background(), sourcePath, digest)

				require.Error(t, err)
				assert.Empty(t, info)
				assert.Contains(t, err.Error(), "not found")
			})

			t.Run("promote rejects non-regular source", func(t *testing.T) {
				fixture := factory.open(t)
				sourcePath := filepath.Join(t.TempDir(), "not-a-file")
				require.NoError(t, os.Mkdir(sourcePath, 0o700))
				digest := mustDigest(t, "hello")

				info, err := fixture.store.Promote(context.Background(), sourcePath, digest)

				require.Error(t, err)
				assert.Empty(t, info)
				assert.True(t, IsNonRegular(err))
			})

			t.Run("promote rejects staged symlink", func(t *testing.T) {
				fixture := factory.open(t)
				stageDir := t.TempDir()
				target := filepath.Join(stageDir, "real-blob")
				require.NoError(t, os.WriteFile(target, []byte("hello"), 0o600))
				sourcePath := filepath.Join(stageDir, "staged-link")
				require.NoError(t, os.Symlink(target, sourcePath))
				digest := mustDigest(t, "hello")

				info, err := fixture.store.Promote(context.Background(), sourcePath, digest)

				require.Error(t, err)
				assert.Empty(t, info)
				assert.True(t, IsNonRegular(err))
				assert.FileExists(t, target)
			})

			t.Run("stat returns blob metadata", func(t *testing.T) {
				fixture := factory.open(t)
				sourcePath, digest := stagedBlob(t, "hello")
				_, err := fixture.store.Promote(context.Background(), sourcePath, digest)
				require.NoError(t, err)

				info, err := fixture.store.Stat(context.Background(), digest)

				require.NoError(t, err)
				assert.Equal(t, digest, info.Digest)
				assert.Equal(t, int64(len("hello")), info.Size)
				assert.Equal(t, path.Join(AlgorithmSHA256, digest.Shard(), digest.String()), info.RelativePath)
			})

			t.Run("open reads stored blob", func(t *testing.T) {
				fixture := factory.open(t)
				sourcePath, digest := stagedBlob(t, "hello")
				_, err := fixture.store.Promote(context.Background(), sourcePath, digest)
				require.NoError(t, err)

				reader, info, err := fixture.store.OpenBlob(context.Background(), digest)
				require.NoError(t, err)
				defer closeBlob(reader)

				body, err := io.ReadAll(reader)
				require.NoError(t, err)
				assert.Equal(t, "hello", string(body))
				assert.Equal(t, digest, info.Digest)
				assert.Equal(t, int64(len("hello")), info.Size)
			})

			t.Run("open returns not found for missing blob", func(t *testing.T) {
				fixture := factory.open(t)
				digest := mustDigest(t, "missing")

				reader, info, err := fixture.store.OpenBlob(context.Background(), digest)

				require.Error(t, err)
				assert.Nil(t, reader)
				assert.Empty(t, info)
				assert.True(t, IsNotFound(err))
			})
		})
	}
}

func TestLocalStorePersistsCanonicalKeysAcrossReopen(t *testing.T) {
	ctx := context.Background()
	casDir := filepath.Join(t.TempDir(), "cas")
	store, err := Open(ctx, Config{Dir: casDir})
	require.NoError(t, err)

	sourcePath, digest := stagedBlob(t, "hello")
	info, err := store.Promote(ctx, sourcePath, digest)
	require.NoError(t, err)
	require.NoError(t, store.Close())

	absoluteBlobPath := filepath.Join(casDir, filepath.FromSlash(info.RelativePath))
	assert.FileExists(t, absoluteBlobPath)
	assert.Equal(t, path.Join(AlgorithmSHA256, digest.Shard(), digest.String()), info.RelativePath)

	reopened, err := Open(ctx, Config{Dir: casDir})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, reopened.Close())
	})

	assert.Equal(t, "hello", readStoredBlob(t, reopened, digest))
}

func TestLocalStorePromoteCreatesRestrictedFilesAndShardDirectories(t *testing.T) {
	fixture := openLocalStoreFixture(t)
	sourcePath, digest := stagedBlob(t, "hello")

	info, err := fixture.store.Promote(context.Background(), sourcePath, digest)

	require.NoError(t, err)
	assertFileMode(t, filepath.Join(fixture.casDir, filepath.FromSlash(info.RelativePath)), filePerm)
	assertFileMode(t, filepath.Join(fixture.casDir, AlgorithmSHA256, digest.Shard()), directoryPerm)
}

func TestLocalStoreOpenBlobReturnsOSFile(t *testing.T) {
	fixture := openLocalStoreFixture(t)
	sourcePath, digest := stagedBlob(t, "hello")
	_, err := fixture.store.Promote(context.Background(), sourcePath, digest)
	require.NoError(t, err)

	reader, _, err := fixture.store.OpenBlob(context.Background(), digest)
	require.NoError(t, err)
	defer closeBlob(reader)

	assert.IsType(t, (*os.File)(nil), reader)
}

func TestLocalStoreOpenBlobRejectsNonRegularBlobPath(t *testing.T) {
	fixture := openLocalStoreFixture(t)
	digest := mustDigest(t, "hello")
	relativePath, err := BlobPath(digest)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(fixture.casDir, filepath.FromSlash(relativePath)), directoryPerm))

	reader, info, err := fixture.store.OpenBlob(context.Background(), digest)

	require.Error(t, err)
	assert.Nil(t, reader)
	assert.Empty(t, info)
	assert.True(t, IsNonRegular(err))
}

func openBlobStoreFixture(t *testing.T) *storeFixture {
	t.Helper()

	store := newBlobStore(memblob.OpenBucket(nil))
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return &storeFixture{
		store: store,
		writeRaw: func(t *testing.T, digest Digest, content string) {
			t.Helper()
			writeRawBlob(t, store.bucket, digest, content)
		},
	}
}

func openLocalStoreFixture(t *testing.T) *storeFixture {
	t.Helper()

	casDir := filepath.Join(t.TempDir(), "cas")
	store, err := Open(context.Background(), Config{Dir: casDir})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return &storeFixture{
		store:  store,
		casDir: casDir,
		writeRaw: func(t *testing.T, digest Digest, content string) {
			t.Helper()
			relativePath, err := BlobPath(digest)
			require.NoError(t, err)
			absolutePath := filepath.Join(casDir, filepath.FromSlash(relativePath))
			require.NoError(t, os.MkdirAll(filepath.Dir(absolutePath), directoryPerm))
			require.NoError(t, os.WriteFile(absolutePath, []byte(content), filePerm))
		},
	}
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
	require.NoError(t, os.WriteFile(sourcePath, []byte(content), 0o600))

	return sourcePath, mustDigest(t, content)
}

func digestFor(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func readStoredBlob(t *testing.T, store Store, digest Digest) string {
	t.Helper()

	reader, _, err := store.OpenBlob(context.Background(), digest)
	require.NoError(t, err)
	defer closeBlob(reader)

	body, err := io.ReadAll(reader)
	require.NoError(t, err)

	return string(body)
}

func writeRawBlob(t *testing.T, bucket *blob.Bucket, digest Digest, content string) {
	t.Helper()

	relativePath, err := BlobPath(digest)
	require.NoError(t, err)
	writer, err := bucket.NewWriter(context.Background(), relativePath, nil)
	require.NoError(t, err)
	_, writeErr := writer.Write([]byte(content))
	closeErr := writer.Close()
	require.NoError(t, writeErr)
	require.NoError(t, closeErr)
}

func assertFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, want, info.Mode().Perm())
}
