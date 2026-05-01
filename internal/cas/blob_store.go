package cas

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"
)

type blobStore struct {
	bucket     *blob.Bucket
	copyBuffer copyBuffer
}

func newBlobStore(bucket *blob.Bucket) *blobStore {
	return &blobStore{
		bucket:     bucket,
		copyBuffer: newCopyBuffer(),
	}
}

func (store *blobStore) Close() error {
	if store == nil || store.bucket == nil {
		return nil
	}

	err := store.bucket.Close()
	store.bucket = nil

	return err
}

func (store *blobStore) Promote(ctx context.Context, sourcePath string, digest Digest) (BlobInfo, error) {
	if err := store.ensureOpen(); err != nil {
		return BlobInfo{}, err
	}
	if err := validateDigest(digest); err != nil {
		return BlobInfo{}, err
	}

	if err := rejectStagedSymlink(sourcePath); err != nil {
		return BlobInfo{}, err
	}

	file, err := os.Open(sourcePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return BlobInfo{}, notFoundPathError{path: sourcePath}
		}

		return BlobInfo{}, fmt.Errorf("open staged blob %q: %w", sourcePath, err)
	}
	defer closeFile(file)

	info, err := file.Stat()
	if err != nil {
		return BlobInfo{}, fmt.Errorf("stat staged blob %q: %w", sourcePath, err)
	}
	if !info.Mode().IsRegular() {
		return BlobInfo{}, nonRegularError{path: sourcePath}
	}

	if _, verifyErr := store.copyBuffer.verifyReader(file, digest); verifyErr != nil {
		return BlobInfo{}, verifyErr
	}

	relativePath, err := BlobPath(digest)
	if err != nil {
		return BlobInfo{}, err
	}

	existing, err := store.verifyExisting(ctx, digest)
	if err == nil {
		return existing, removePromotedSource(sourcePath)
	}
	if !IsNotFound(err) {
		return BlobInfo{}, err
	}

	if _, seekErr := file.Seek(0, io.SeekStart); seekErr != nil {
		return BlobInfo{}, fmt.Errorf("rewind staged blob %q: %w", sourcePath, seekErr)
	}

	if uploadErr := store.upload(ctx, relativePath, file); uploadErr != nil {
		if gcerrors.Code(uploadErr) == gcerrors.FailedPrecondition {
			return store.promoteExisting(ctx, sourcePath, digest)
		}

		return BlobInfo{}, uploadErr
	}

	installed := BlobInfo{
		Digest:       digest,
		RelativePath: relativePath,
		Size:         info.Size(),
	}

	return installed, removePromotedSource(sourcePath)
}

func (store *blobStore) OpenBlob(ctx context.Context, digest Digest) (BlobReader, BlobInfo, error) {
	if err := store.ensureOpen(); err != nil {
		return nil, BlobInfo{}, err
	}
	info, err := store.Stat(ctx, digest)
	if err != nil {
		return nil, BlobInfo{}, err
	}

	reader, err := store.bucket.NewRangeReader(ctx, info.RelativePath, 0, -1, nil)
	if err != nil {
		return nil, BlobInfo{}, store.mapBlobError(err, digest, "open cas blob")
	}

	return reader, info, nil
}

func (store *blobStore) Stat(ctx context.Context, digest Digest) (BlobInfo, error) {
	if err := store.ensureOpen(); err != nil {
		return BlobInfo{}, err
	}
	if err := validateDigest(digest); err != nil {
		return BlobInfo{}, err
	}

	relativePath, err := BlobPath(digest)
	if err != nil {
		return BlobInfo{}, err
	}

	attributes, err := store.bucket.Attributes(ctx, relativePath)
	if err != nil {
		return BlobInfo{}, store.mapBlobError(err, digest, "stat cas blob")
	}

	return BlobInfo{
		Digest:       digest,
		RelativePath: relativePath,
		Size:         attributes.Size,
	}, nil
}

func (store *blobStore) ensureOpen() error {
	if store == nil || store.bucket == nil {
		return errors.New("cas store is not open")
	}

	return nil
}

func (store *blobStore) promoteExisting(ctx context.Context, sourcePath string, digest Digest) (BlobInfo, error) {
	existing, err := store.verifyExisting(ctx, digest)
	if err != nil {
		return BlobInfo{}, err
	}

	return existing, removePromotedSource(sourcePath)
}

func (store *blobStore) verifyExisting(ctx context.Context, digest Digest) (BlobInfo, error) {
	reader, info, err := store.OpenBlob(ctx, digest)
	if err != nil {
		return BlobInfo{}, err
	}
	defer closeBlob(reader)

	size, err := store.copyBuffer.verifyReader(reader, digest)
	if err != nil {
		return BlobInfo{}, corruptBlobError{digest: digest, err: err}
	}
	info.Size = size

	return info, nil
}

func (store *blobStore) upload(ctx context.Context, relativePath string, reader io.Reader) error {
	writeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	writer, err := store.bucket.NewWriter(writeCtx, relativePath, &blob.WriterOptions{IfNotExist: true})
	if err != nil {
		return fmt.Errorf("create cas blob %q: %w", relativePath, err)
	}

	if _, err := store.copyBuffer.copy(writer, reader); err != nil {
		cancel()
		_ = writer.Close()

		return fmt.Errorf("write cas blob %q: %w", relativePath, err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("commit cas blob %q: %w", relativePath, err)
	}

	return nil
}

func (store *blobStore) mapBlobError(err error, digest Digest, operation string) error {
	if gcerrors.Code(err) == gcerrors.NotFound {
		return notFoundError{digest: digest}
	}

	relativePath, pathErr := BlobPath(digest)
	if pathErr != nil {
		return pathErr
	}

	return fmt.Errorf("%s %q: %w", operation, relativePath, err)
}

var _ Store = (*blobStore)(nil)
