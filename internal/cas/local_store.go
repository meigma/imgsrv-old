package cas

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type localStore struct {
	dir        string
	root       *os.Root
	copyBuffer copyBuffer
}

func openLocalStore(dir string) (*localStore, error) {
	if dir == "" {
		return nil, errors.New("cas directory is required")
	}
	if err := os.MkdirAll(filepath.Join(dir, AlgorithmSHA256), directoryPerm); err != nil {
		return nil, fmt.Errorf("prepare cas directory %q: %w", dir, err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open cas root %q: %w", dir, err)
	}

	return &localStore{
		dir:        dir,
		root:       root,
		copyBuffer: newCopyBuffer(),
	}, nil
}

func (store *localStore) Close() error {
	if store == nil || store.root == nil {
		return nil
	}

	err := store.root.Close()
	store.root = nil

	return err
}

// Promote moves a verified staged file into the local CAS without overwriting an existing blob.
//
// The staged file is opened once and hashed, fchmod'd, and fsynced through the
// resulting descriptor; only the final [os.Link] re-resolves sourcePath. A
// residual TOCTOU window therefore exists between hash and link if anything
// other than the service can write to the staging directory. Callers must keep
// staging service-private (mode 0700, owned by the service uid).
func (store *localStore) Promote(_ context.Context, sourcePath string, digest Digest) (BlobInfo, error) {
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

	if _, err := store.copyBuffer.verifyReader(file, digest); err != nil {
		return BlobInfo{}, err
	}
	if err := file.Chmod(filePerm); err != nil {
		return BlobInfo{}, fmt.Errorf("set staged blob permissions %q: %w", sourcePath, err)
	}
	if err := file.Sync(); err != nil {
		return BlobInfo{}, fmt.Errorf("fsync staged blob %q: %w", sourcePath, err)
	}

	return store.installFile(sourcePath, digest, info.Size())
}

func (store *localStore) OpenBlob(_ context.Context, digest Digest) (BlobReader, BlobInfo, error) {
	if err := store.ensureOpen(); err != nil {
		return nil, BlobInfo{}, err
	}
	if err := validateDigest(digest); err != nil {
		return nil, BlobInfo{}, err
	}

	relativePath, err := BlobPath(digest)
	if err != nil {
		return nil, BlobInfo{}, err
	}

	file, err := store.root.Open(filepath.FromSlash(relativePath))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, BlobInfo{}, notFoundError{digest: digest}
		}

		return nil, BlobInfo{}, fmt.Errorf("open cas blob %q: %w", relativePath, err)
	}

	info, err := file.Stat()
	if err != nil {
		closeFile(file)

		return nil, BlobInfo{}, fmt.Errorf("stat cas blob %q: %w", relativePath, err)
	}
	if !info.Mode().IsRegular() {
		closeFile(file)

		return nil, BlobInfo{}, nonRegularError{path: relativePath}
	}

	return file, BlobInfo{
		Digest:       digest,
		RelativePath: relativePath,
		Size:         info.Size(),
	}, nil
}

func (store *localStore) Stat(_ context.Context, digest Digest) (BlobInfo, error) {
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

	info, err := store.root.Stat(filepath.FromSlash(relativePath))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return BlobInfo{}, notFoundError{digest: digest}
		}

		return BlobInfo{}, fmt.Errorf("stat cas blob %q: %w", relativePath, err)
	}
	if !info.Mode().IsRegular() {
		return BlobInfo{}, nonRegularError{path: relativePath}
	}

	return BlobInfo{
		Digest:       digest,
		RelativePath: relativePath,
		Size:         info.Size(),
	}, nil
}

func (store *localStore) ensureOpen() error {
	if store == nil || store.root == nil {
		return errors.New("cas store is not open")
	}

	return nil
}

func (store *localStore) installFile(sourcePath string, digest Digest, size int64) (BlobInfo, error) {
	relativePath, err := BlobPath(digest)
	if err != nil {
		return BlobInfo{}, err
	}

	shardRel := filepath.Join(AlgorithmSHA256, digest.Shard())
	if err := store.root.MkdirAll(shardRel, directoryPerm); err != nil {
		return BlobInfo{}, fmt.Errorf("prepare cas shard %q: %w", shardRel, err)
	}

	targetPath := filepath.Join(store.dir, filepath.FromSlash(relativePath))
	linkErr := os.Link(sourcePath, targetPath)
	if linkErr == nil {
		// fsync the shard directory so the new dirent survives a crash; the
		// staged file's data is already durable from Promote's file.Sync.
		// macOS treats this as a no-op; Linux requires it for dirent durability.
		if err := syncDir(filepath.Dir(targetPath)); err != nil {
			return BlobInfo{}, err
		}
		if err := removePromotedSource(sourcePath); err != nil {
			return BlobInfo{}, err
		}

		return BlobInfo{
			Digest:       digest,
			RelativePath: relativePath,
			Size:         size,
		}, nil
	}

	if !errors.Is(linkErr, fs.ErrExist) {
		return BlobInfo{}, fmt.Errorf("install cas blob %q: %w", relativePath, linkErr)
	}

	info, verifyErr := store.verifyExisting(digest)
	if verifyErr != nil {
		return BlobInfo{}, verifyErr
	}
	if removeErr := os.Remove(sourcePath); removeErr != nil {
		return BlobInfo{}, fmt.Errorf("remove idempotent source blob %q: %w", sourcePath, removeErr)
	}

	return info, nil
}

func (store *localStore) verifyExisting(digest Digest) (BlobInfo, error) {
	file, info, err := store.OpenBlob(context.Background(), digest)
	if err != nil {
		return BlobInfo{}, err
	}
	defer closeBlob(file)

	size, err := store.copyBuffer.verifyReader(file, digest)
	if err != nil {
		return BlobInfo{}, corruptBlobError{digest: digest, err: err}
	}
	info.Size = size

	return info, nil
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open cas shard %q: %w", path, err)
	}
	defer closeFile(dir)
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("fsync cas shard %q: %w", path, err)
	}

	return nil
}

var _ Store = (*localStore)(nil)
