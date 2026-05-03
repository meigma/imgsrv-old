package storage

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
)

type filesystemFixture struct {
	root  string
	store *FilesystemStore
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
			value: validDigest.String(),
		},
		{
			name:    "uppercase digest",
			value:   strings.ToUpper(validDigest.String()),
			wantErr: true,
		},
		{
			name:    "short digest",
			value:   validDigest.String()[:digestHexLength-1],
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
				assert.True(t, IsInvalid(err))
				assert.Empty(t, digest)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, Digest(test.value), digest)
		})
	}
}

func TestStorageKeysValidateDurableReferences(t *testing.T) {
	digest := digestFor("hello")

	publishedKey, err := PublishedImageKey(digest)
	require.NoError(t, err)
	assert.Equal(t, path.Join("cas", AlgorithmSHA256, digest.Shard(), digest.String()), publishedKey)

	ref, err := PendingImageRefForJob("job_123")
	require.NoError(t, err)
	assert.Equal(t, "ingress/jobs/job_123/source.qcow2", ref.Key())
	assert.Equal(t, "job_123", ref.JobID())

	parsed, err := ParsePendingImageRef(ref.Key())
	require.NoError(t, err)
	assert.Equal(t, ref, parsed)

	invalidRefs := []string{
		"",
		"/ingress/jobs/job_123/source.qcow2",
		"ingress/jobs/../source.qcow2",
		"ingress/jobs/job/extra/source.qcow2",
		"ingress/jobs/job_123/other.qcow2",
		"cas/sha256/2c/" + digest.String(),
		"ingress/jobs/.hidden/source.qcow2",
	}
	for _, invalidRef := range invalidRefs {
		t.Run("rejects "+invalidRef, func(t *testing.T) {
			_, parseErr := ParsePendingImageRef(invalidRef)

			require.Error(t, parseErr)
			assert.True(t, IsInvalid(parseErr))
		})
	}

	_, err = PublishedImageKey(Digest("not-a-digest"))
	require.Error(t, err)
	assert.True(t, IsInvalid(err))
}

func TestFilesystemStoreAcceptsUploadedImageIntoPendingStorage(t *testing.T) {
	fixture := newFilesystemFixture(t)
	uploaded := writeUploadedImage(t, "hello")
	expectedDigest := digestFor("hello")

	pending, err := fixture.store.AcceptUploadedImage(context.Background(), AcceptUploadedImageInput{
		JobID:          "job_123",
		Uploaded:       uploaded,
		ExpectedDigest: expectedDigest,
	})

	require.NoError(t, err)
	require.NoError(t, pending.Validate())
	assert.Equal(t, expectedDigest, pending.Digest)
	assert.Equal(t, int64(len("hello")), pending.SizeBytes)
	assert.Equal(t, "ingress/jobs/job_123/source.qcow2", pending.Key)
	assert.Equal(t, "hello", readRootObject(t, fixture.root, pending.Key))
	assert.FileExists(t, uploaded.LocalPath)

	stat, err := fixture.store.StatPendingImage(context.Background(), pending.Ref)
	require.NoError(t, err)
	assert.Equal(t, pending, stat)
}

func TestFilesystemStoreRejectsUploadedDigestMismatchWithoutPendingObject(t *testing.T) {
	fixture := newFilesystemFixture(t)
	uploaded := writeUploadedImage(t, "hello")
	ref := mustPendingRef(t, "job_123")
	wrongDigest := digestFor("goodbye")

	pending, err := fixture.store.AcceptUploadedImage(context.Background(), AcceptUploadedImageInput{
		JobID:          "job_123",
		Uploaded:       uploaded,
		ExpectedDigest: wrongDigest,
	})

	require.Error(t, err)
	assert.True(t, IsDigestMismatch(err))
	assert.Empty(t, pending)
	assert.NoFileExists(t, rootObjectPath(fixture.root, ref.Key()))

	reader, _, openErr := fixture.store.OpenPendingImage(context.Background(), ref)
	require.Error(t, openErr)
	assert.True(t, IsNotFound(openErr))
	assert.Nil(t, reader)
}

func TestFilesystemStoreOpensPendingImageByRef(t *testing.T) {
	fixture := newFilesystemFixture(t)
	pending := acceptUploadedImage(t, fixture)

	reader, opened, err := fixture.store.OpenPendingImage(context.Background(), pending.Ref)
	require.NoError(t, err)
	defer closeImageReader(reader)

	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(body))
	assert.Equal(t, pending, opened)
}

func TestFilesystemStorePublishesPendingImageToFinalCASPath(t *testing.T) {
	fixture := newFilesystemFixture(t)
	pending := acceptUploadedImage(t, fixture)

	published, err := fixture.store.PublishPendingImage(context.Background(), PublishPendingImageInput{
		Pending: pending.Ref,
		Digest:  pending.Digest,
	})

	require.NoError(t, err)
	require.NoError(t, published.Validate())
	assert.Equal(t, pending.Digest, published.Digest)
	assert.Equal(t, int64(len("hello")), published.SizeBytes)
	assert.Equal(t, path.Join("cas", AlgorithmSHA256, pending.Digest.Shard(), pending.Digest.String()), published.Key)
	assert.Equal(t, "hello", readRootObject(t, fixture.root, published.Key))
	assert.Equal(t, "hello", readRootObject(t, fixture.root, pending.Key))
}

func TestFilesystemStoreRejectsPublishDigestMismatchWithoutFinalObject(t *testing.T) {
	fixture := newFilesystemFixture(t)
	pending := acceptUploadedImage(t, fixture)
	wrongDigest := digestFor("goodbye")
	finalKey, err := PublishedImageKey(wrongDigest)
	require.NoError(t, err)

	published, err := fixture.store.PublishPendingImage(context.Background(), PublishPendingImageInput{
		Pending: pending.Ref,
		Digest:  wrongDigest,
	})

	require.Error(t, err)
	assert.True(t, IsDigestMismatch(err))
	assert.Empty(t, published)
	assert.NoFileExists(t, rootObjectPath(fixture.root, finalKey))
}

func TestFilesystemStorePublishIsIdempotentForMatchingExistingFinalBlob(t *testing.T) {
	fixture := newFilesystemFixture(t)
	pending := acceptUploadedImage(t, fixture)

	first, err := fixture.store.PublishPendingImage(context.Background(), PublishPendingImageInput{
		Pending: pending.Ref,
		Digest:  pending.Digest,
	})
	require.NoError(t, err)
	second, err := fixture.store.PublishPendingImage(context.Background(), PublishPendingImageInput{
		Pending: pending.Ref,
		Digest:  pending.Digest,
	})

	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Equal(t, "hello", readRootObject(t, fixture.root, first.Key))
}

func TestFilesystemStorePublishRejectsCorruptExistingFinalBlob(t *testing.T) {
	fixture := newFilesystemFixture(t)
	pending := acceptUploadedImage(t, fixture)
	finalKey, err := PublishedImageKey(pending.Digest)
	require.NoError(t, err)
	writeRootObject(t, fixture.root, finalKey, "corrupt")

	published, err := fixture.store.PublishPendingImage(context.Background(), PublishPendingImageInput{
		Pending: pending.Ref,
		Digest:  pending.Digest,
	})

	require.Error(t, err)
	assert.True(t, IsCorrupt(err))
	assert.Empty(t, published)
	assert.Equal(t, "corrupt", readRootObject(t, fixture.root, finalKey))
	assert.Equal(t, "hello", readRootObject(t, fixture.root, pending.Key))
}

func TestFilesystemStoreOpensAndStatsPublishedImage(t *testing.T) {
	fixture := newFilesystemFixture(t)
	pending := acceptUploadedImage(t, fixture)
	published, err := fixture.store.PublishPendingImage(context.Background(), PublishPendingImageInput{
		Pending: pending.Ref,
		Digest:  pending.Digest,
	})
	require.NoError(t, err)

	reader, opened, err := fixture.store.OpenPublishedImage(context.Background(), published.Digest)
	require.NoError(t, err)
	defer closeImageReader(reader)
	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	stat, err := fixture.store.StatPublishedImage(context.Background(), published.Digest)

	require.NoError(t, err)
	assert.Equal(t, "hello", string(body))
	assert.Equal(t, published, opened)
	assert.Equal(t, published, stat)
}

func TestFilesystemStoreDeletePendingImageRemovesIngressObject(t *testing.T) {
	fixture := newFilesystemFixture(t)
	pending := acceptUploadedImage(t, fixture)

	err := fixture.store.DeletePendingImage(context.Background(), pending.Ref)

	require.NoError(t, err)
	assert.NoFileExists(t, rootObjectPath(fixture.root, pending.Key))
	reader, _, err := fixture.store.OpenPendingImage(context.Background(), pending.Ref)
	require.Error(t, err)
	assert.True(t, IsNotFound(err))
	assert.Nil(t, reader)
	assert.NoError(t, fixture.store.DeletePendingImage(context.Background(), pending.Ref))
}

func TestFilesystemStoreRejectsInvalidInputs(t *testing.T) {
	fixture := newFilesystemFixture(t)
	invalidRef := PendingImageRef("ingress/jobs/../source.qcow2")
	invalidDigest := Digest("not-a-digest")

	pendingReader, pending, err := fixture.store.OpenPendingImage(context.Background(), invalidRef)
	require.Error(t, err)
	assert.True(t, IsInvalid(err))
	assert.Nil(t, pendingReader)
	assert.Empty(t, pending)

	_, err = fixture.store.StatPendingImage(context.Background(), invalidRef)
	require.Error(t, err)
	assert.True(t, IsInvalid(err))

	err = fixture.store.DeletePendingImage(context.Background(), invalidRef)
	require.Error(t, err)
	assert.True(t, IsInvalid(err))

	publishedReader, published, err := fixture.store.OpenPublishedImage(context.Background(), invalidDigest)
	require.Error(t, err)
	assert.True(t, IsInvalid(err))
	assert.Nil(t, publishedReader)
	assert.Empty(t, published)

	_, err = fixture.store.StatPublishedImage(context.Background(), invalidDigest)
	require.Error(t, err)
	assert.True(t, IsInvalid(err))

	_, err = fixture.store.PublishPendingImage(context.Background(), PublishPendingImageInput{
		Pending: mustPendingRef(t, "job_123"),
		Digest:  invalidDigest,
	})
	require.Error(t, err)
	assert.True(t, IsInvalid(err))
}

func newFilesystemFixture(t *testing.T) filesystemFixture {
	t.Helper()

	root := filepath.Join(t.TempDir(), "storage")
	store, err := OpenFilesystemStore(root)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return filesystemFixture{
		root:  root,
		store: store,
	}
}

func acceptUploadedImage(t *testing.T, fixture filesystemFixture) PendingImage {
	t.Helper()

	pending, err := fixture.store.AcceptUploadedImage(context.Background(), AcceptUploadedImageInput{
		JobID:    "job_123",
		Uploaded: writeUploadedImage(t, "hello"),
	})
	require.NoError(t, err)

	return pending
}

func writeUploadedImage(t *testing.T, content string) UploadedImage {
	t.Helper()

	path := filepath.Join(t.TempDir(), "upload.qcow2")
	require.NoError(t, os.WriteFile(path, []byte(content), filePerm))

	return UploadedImage{LocalPath: path}
}

func digestFor(content string) Digest {
	sum := sha256.Sum256([]byte(content))
	digest, err := ParseSHA256Digest(hex.EncodeToString(sum[:]))
	if err != nil {
		panic(err)
	}

	return digest
}

func mustPendingRef(t *testing.T, jobID string) PendingImageRef {
	t.Helper()

	ref, err := PendingImageRefForJob(jobID)
	require.NoError(t, err)

	return ref
}

func rootObjectPath(root string, key string) string {
	return filepath.Join(root, filepath.FromSlash(key))
}

func readRootObject(t *testing.T, root string, key string) string {
	t.Helper()

	body, err := os.ReadFile(rootObjectPath(root, key))
	require.NoError(t, err)

	return string(body)
}

func writeRootObject(t *testing.T, root string, key string, content string) {
	t.Helper()

	objectPath := rootObjectPath(root, key)
	require.NoError(t, os.MkdirAll(filepath.Dir(objectPath), directoryPerm))
	require.NoError(t, os.WriteFile(objectPath, []byte(content), filePerm))
}
