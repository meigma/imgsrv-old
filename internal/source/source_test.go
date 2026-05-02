package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

func TestLocalReaderOpenReadsLocalPathSource(t *testing.T) {
	sourcePath, digest := writeLocalSource(t, "qcow2 bytes")
	artifact := acceptedSourceArtifact(t, sourcePath, digest, int64(len("qcow2 bytes")))

	reader, err := (LocalReader{}).Open(context.Background(), artifact)
	require.NoError(t, err)
	defer reader.Close()

	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "qcow2 bytes", string(body))
}

func TestLocalReaderOpenRejectsUnsupportedLocationKind(t *testing.T) {
	artifact := acceptedSourceArtifact(t, "bucket/key", mustSourceDigest(t, "qcow2 bytes"), 123)
	artifact.Location.Kind = "object"

	reader, err := (LocalReader{}).Open(context.Background(), artifact)

	require.Error(t, err)
	assert.Nil(t, reader)
	assert.ErrorIs(t, err, ErrUnsupportedLocationKind)
}

func TestImportToCASPromotesLocalSource(t *testing.T) {
	ctx := context.Background()
	store, err := cas.Open(ctx, cas.Config{Dir: filepath.Join(t.TempDir(), "cas")})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})
	sourcePath, digest := writeLocalSource(t, "qcow2 bytes")
	artifact := acceptedSourceArtifact(t, sourcePath, digest, int64(len("qcow2 bytes")))

	info, err := ImportToCAS(ctx, store, artifact)

	require.NoError(t, err)
	assert.NoFileExists(t, sourcePath)
	assert.Equal(t, digest, info.Digest)
	assert.Equal(t, path.Join(cas.AlgorithmSHA256, digest.Shard(), digest.String()), info.RelativePath)
	assert.Equal(t, int64(len("qcow2 bytes")), info.Size)
	assert.Equal(t, "qcow2 bytes", readCASBlob(t, store, digest))
}

func TestImportToCASRejectsUnsupportedLocationKindWithoutTouchingCAS(t *testing.T) {
	ctx := context.Background()
	store := &recordingCASStore{}
	artifact := acceptedSourceArtifact(t, "bucket/key", mustSourceDigest(t, "qcow2 bytes"), 123)
	artifact.Location.Kind = "object"

	info, err := ImportToCAS(ctx, store, artifact)

	require.Error(t, err)
	assert.Empty(t, info)
	require.ErrorIs(t, err, ErrUnsupportedLocationKind)
	assert.Zero(t, store.promoteCalls)
}

func TestImportToCASDelegatesDigestMismatchToCAS(t *testing.T) {
	ctx := context.Background()
	store, err := cas.Open(ctx, cas.Config{Dir: filepath.Join(t.TempDir(), "cas")})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})
	sourcePath, _ := writeLocalSource(t, "actual bytes")
	artifact := acceptedSourceArtifact(t, sourcePath, mustSourceDigest(t, "expected bytes"), int64(len("actual bytes")))

	info, err := ImportToCAS(ctx, store, artifact)

	require.Error(t, err)
	assert.Empty(t, info)
	assert.Contains(t, err.Error(), "digest mismatch")
	assert.FileExists(t, sourcePath)
}

func acceptedSourceArtifact(
	t *testing.T,
	sourcePath string,
	digest cas.Digest,
	size int64,
) catalog.AcceptedSourceArtifact {
	t.Helper()

	artifact := catalog.AcceptedSourceArtifact{
		Format:         catalog.ImageFormatQCOW2,
		SourceFilename: "disk.qcow2",
		Location: catalog.SourceLocation{
			Kind:  catalog.SourceLocationLocalPath,
			Value: sourcePath,
		},
		SourceSHA256: digest,
		SizeBytes:    size,
	}
	require.NoError(t, artifact.Validate())

	return artifact
}

func writeLocalSource(t *testing.T, content string) (string, cas.Digest) {
	t.Helper()

	sourcePath := filepath.Join(t.TempDir(), "disk.qcow2")
	require.NoError(t, os.WriteFile(sourcePath, []byte(content), 0o600))

	return sourcePath, mustSourceDigest(t, content)
}

func mustSourceDigest(t *testing.T, content string) cas.Digest {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	digest, err := cas.ParseSHA256Digest(hex.EncodeToString(sum[:]))
	require.NoError(t, err)

	return digest
}

func readCASBlob(t *testing.T, store cas.Store, digest cas.Digest) string {
	t.Helper()

	reader, _, err := store.OpenBlob(context.Background(), digest)
	require.NoError(t, err)
	defer reader.Close()

	body, err := io.ReadAll(reader)
	require.NoError(t, err)

	return string(body)
}

type recordingCASStore struct {
	promoteCalls int
}

func (store *recordingCASStore) Promote(context.Context, string, cas.Digest) (cas.BlobInfo, error) {
	store.promoteCalls++

	return cas.BlobInfo{}, errors.New("unexpected promote")
}

func (store *recordingCASStore) OpenBlob(context.Context, cas.Digest) (cas.BlobReader, cas.BlobInfo, error) {
	return nil, cas.BlobInfo{}, errors.New("unexpected open blob")
}

func (store *recordingCASStore) Stat(context.Context, cas.Digest) (cas.BlobInfo, error) {
	return cas.BlobInfo{}, errors.New("unexpected stat")
}

func (store *recordingCASStore) Close() error {
	return nil
}
