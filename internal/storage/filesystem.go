package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
)

const (
	directoryPerm          = 0o700
	filePerm               = 0o600
	copyBufferSize         = 1 << 20
	tempObjectNameAttempts = 16
	tempObjectSuffixBytes  = 8
)

// FilesystemStore stores pending and published images under one shared filesystem root.
type FilesystemStore struct {
	rootDir    string
	root       *os.Root
	copyBuffer copyBuffer
}

type copyBuffer struct {
	pool sync.Pool
}

// OpenFilesystemStore opens a shared filesystem-backed storage store.
func OpenFilesystemStore(rootDir string) (*FilesystemStore, error) {
	if rootDir == "" {
		return nil, fmt.Errorf("%w: filesystem storage root is required", ErrInvalid)
	}

	absoluteRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve filesystem storage root: %w", err)
	}
	if mkdirErr := os.MkdirAll(filepath.Join(absoluteRoot, pendingImageKeyPrefix), directoryPerm); mkdirErr != nil {
		return nil, fmt.Errorf("prepare pending storage root: %w", mkdirErr)
	}
	if mkdirErr := os.MkdirAll(filepath.Join(absoluteRoot, "cas", AlgorithmSHA256), directoryPerm); mkdirErr != nil {
		return nil, fmt.Errorf("prepare published storage root: %w", mkdirErr)
	}

	root, err := os.OpenRoot(absoluteRoot)
	if err != nil {
		return nil, fmt.Errorf("open filesystem storage root: %w", err)
	}

	return &FilesystemStore{
		rootDir:    absoluteRoot,
		root:       root,
		copyBuffer: newCopyBuffer(),
	}, nil
}

// AcceptUploadedImage copies a node-local completed upload into shared pending storage.
func (store *FilesystemStore) AcceptUploadedImage(
	ctx context.Context,
	input AcceptUploadedImageInput,
) (PendingImage, error) {
	if err := ctx.Err(); err != nil {
		return PendingImage{}, err
	}
	if err := store.ensureOpen(); err != nil {
		return PendingImage{}, err
	}
	if err := input.validate(); err != nil {
		return PendingImage{}, err
	}

	ref, err := PendingImageRefForJob(input.JobID)
	if err != nil {
		return PendingImage{}, err
	}
	source, err := openUploadedImage(input.Uploaded)
	if err != nil {
		return PendingImage{}, err
	}
	defer closeFile(source)

	pendingDir := path.Dir(ref.Key())
	if mkdirErr := store.root.MkdirAll(filepath.FromSlash(pendingDir), directoryPerm); mkdirErr != nil {
		return PendingImage{}, fmt.Errorf("prepare pending image directory: %w", mkdirErr)
	}

	tempRel, digest, sizeBytes, err := store.writeTempObject(ctx, pendingDir, ".source.qcow2.tmp-", source)
	if err != nil {
		return PendingImage{}, err
	}
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = store.root.Remove(filepath.FromSlash(tempRel))
		}
	}()

	if input.ExpectedDigest != "" && digest != input.ExpectedDigest {
		return PendingImage{}, digestMismatchError{expected: input.ExpectedDigest, actual: digest}
	}

	pending, err := store.installPendingTemp(ctx, tempRel, ref, digest, sizeBytes)
	if err != nil {
		return PendingImage{}, err
	}
	cleanupTemp = false

	return pending, nil
}

// OpenPendingImage opens a shared pending image by durable reference.
func (store *FilesystemStore) OpenPendingImage(
	ctx context.Context,
	ref PendingImageRef,
) (ImageReader, PendingImage, error) {
	if err := ctx.Err(); err != nil {
		return nil, PendingImage{}, err
	}
	if err := store.ensureOpen(); err != nil {
		return nil, PendingImage{}, err
	}
	if err := ref.Validate(); err != nil {
		return nil, PendingImage{}, err
	}

	file, digest, sizeBytes, err := store.openAndDigest(ctx, ref.Key(), "pending image")
	if err != nil {
		return nil, PendingImage{}, err
	}

	return file, PendingImage{
		Ref:       ref,
		Digest:    digest,
		SizeBytes: sizeBytes,
		Key:       ref.Key(),
	}, nil
}

// StatPendingImage returns metadata for a shared pending image by durable reference.
func (store *FilesystemStore) StatPendingImage(ctx context.Context, ref PendingImageRef) (PendingImage, error) {
	if err := ctx.Err(); err != nil {
		return PendingImage{}, err
	}
	if err := store.ensureOpen(); err != nil {
		return PendingImage{}, err
	}

	return store.statPendingImage(ctx, ref)
}

// PublishPendingImage finalizes a shared pending image into immutable CAS storage.
func (store *FilesystemStore) PublishPendingImage(
	ctx context.Context,
	input PublishPendingImageInput,
) (PublishedImage, error) {
	if err := ctx.Err(); err != nil {
		return PublishedImage{}, err
	}
	if err := store.ensureOpen(); err != nil {
		return PublishedImage{}, err
	}
	if err := input.validate(); err != nil {
		return PublishedImage{}, err
	}

	pendingFile, err := store.openRegularObject(input.Pending.Key(), "pending image")
	if err != nil {
		return PublishedImage{}, err
	}
	defer closeFile(pendingFile)

	finalKey, err := PublishedImageKey(input.Digest)
	if err != nil {
		return PublishedImage{}, err
	}
	finalDir := path.Dir(finalKey)
	if mkdirErr := store.root.MkdirAll(filepath.FromSlash(finalDir), directoryPerm); mkdirErr != nil {
		return PublishedImage{}, fmt.Errorf("prepare published image directory: %w", mkdirErr)
	}

	tempRel, copiedDigest, sizeBytes, err := store.writeTempObject(ctx, finalDir, ".published.qcow2.tmp-", pendingFile)
	if err != nil {
		return PublishedImage{}, err
	}
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = store.root.Remove(filepath.FromSlash(tempRel))
		}
	}()
	if copiedDigest != input.Digest {
		return PublishedImage{}, digestMismatchError{expected: input.Digest, actual: copiedDigest}
	}

	published, err := store.installPublishedTemp(ctx, tempRel, input.Digest, sizeBytes)
	if err != nil {
		return PublishedImage{}, err
	}
	cleanupTemp = false

	return published, nil
}

// OpenPublishedImage opens an immutable CAS object by digest.
func (store *FilesystemStore) OpenPublishedImage(
	ctx context.Context,
	digest Digest,
) (ImageReader, PublishedImage, error) {
	if err := ctx.Err(); err != nil {
		return nil, PublishedImage{}, err
	}
	if err := store.ensureOpen(); err != nil {
		return nil, PublishedImage{}, err
	}
	if err := digest.Validate(); err != nil {
		return nil, PublishedImage{}, err
	}

	key, err := PublishedImageKey(digest)
	if err != nil {
		return nil, PublishedImage{}, err
	}
	file, actualDigest, sizeBytes, err := store.openAndDigest(ctx, key, "published image")
	if err != nil {
		return nil, PublishedImage{}, err
	}
	if actualDigest != digest {
		closeFile(file)

		return nil, PublishedImage{}, corruptObjectError{
			key: key,
			err: digestMismatchError{
				expected: digest,
				actual:   actualDigest,
			},
		}
	}

	return file, PublishedImage{
		Digest:    digest,
		SizeBytes: sizeBytes,
		Key:       key,
	}, nil
}

// StatPublishedImage returns metadata for an immutable CAS object by digest.
func (store *FilesystemStore) StatPublishedImage(ctx context.Context, digest Digest) (PublishedImage, error) {
	reader, image, err := store.OpenPublishedImage(ctx, digest)
	if err != nil {
		return PublishedImage{}, err
	}
	defer closeImageReader(reader)

	return image, nil
}

// DeletePendingImage removes a shared pending image after publication or abandonment.
func (store *FilesystemStore) DeletePendingImage(ctx context.Context, ref PendingImageRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := store.ensureOpen(); err != nil {
		return err
	}
	if err := ref.Validate(); err != nil {
		return err
	}

	err := store.root.Remove(filepath.FromSlash(ref.Key()))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete pending image %q: %w", ref.Key(), err)
	}
	_ = store.root.Remove(filepath.FromSlash(path.Dir(ref.Key())))

	return nil
}

// Close releases filesystem store resources.
func (store *FilesystemStore) Close() error {
	if store == nil || store.root == nil {
		return nil
	}

	err := store.root.Close()
	store.root = nil

	return err
}

func (store *FilesystemStore) statPendingImage(ctx context.Context, ref PendingImageRef) (PendingImage, error) {
	if err := ref.Validate(); err != nil {
		return PendingImage{}, err
	}

	file, digest, sizeBytes, err := store.openAndDigest(ctx, ref.Key(), "pending image")
	if err != nil {
		return PendingImage{}, err
	}
	defer closeFile(file)

	return PendingImage{
		Ref:       ref,
		Digest:    digest,
		SizeBytes: sizeBytes,
		Key:       ref.Key(),
	}, nil
}

func (store *FilesystemStore) installPendingTemp(
	ctx context.Context,
	tempRel string,
	ref PendingImageRef,
	digest Digest,
	sizeBytes int64,
) (PendingImage, error) {
	if err := ctx.Err(); err != nil {
		return PendingImage{}, err
	}

	key := ref.Key()
	linkErr := store.root.Link(filepath.FromSlash(tempRel), filepath.FromSlash(key))
	if linkErr == nil {
		if syncErr := store.syncObjectDir(key); syncErr != nil {
			return PendingImage{}, syncErr
		}
		if removeErr := store.root.Remove(filepath.FromSlash(tempRel)); removeErr != nil {
			return PendingImage{}, fmt.Errorf("remove pending temp object: %w", removeErr)
		}

		return PendingImage{
			Ref:       ref,
			Digest:    digest,
			SizeBytes: sizeBytes,
			Key:       key,
		}, nil
	} else if !errors.Is(linkErr, fs.ErrExist) {
		return PendingImage{}, fmt.Errorf("install pending image %q: %w", key, linkErr)
	}

	existing, err := store.statPendingImage(ctx, ref)
	if err != nil {
		return PendingImage{}, err
	}
	if existing.Digest != digest || existing.SizeBytes != sizeBytes {
		return PendingImage{}, fmt.Errorf("%w: pending image %q already exists with different bytes", ErrConflict, key)
	}
	if err := store.root.Remove(filepath.FromSlash(tempRel)); err != nil {
		return PendingImage{}, fmt.Errorf("remove idempotent pending temp object: %w", err)
	}

	return existing, nil
}

func (store *FilesystemStore) installPublishedTemp(
	ctx context.Context,
	tempRel string,
	digest Digest,
	sizeBytes int64,
) (PublishedImage, error) {
	if err := ctx.Err(); err != nil {
		return PublishedImage{}, err
	}

	key, err := PublishedImageKey(digest)
	if err != nil {
		return PublishedImage{}, err
	}
	linkErr := store.root.Link(filepath.FromSlash(tempRel), filepath.FromSlash(key))
	if linkErr == nil {
		if syncErr := store.syncObjectDir(key); syncErr != nil {
			return PublishedImage{}, syncErr
		}
		if removeErr := store.root.Remove(filepath.FromSlash(tempRel)); removeErr != nil {
			return PublishedImage{}, fmt.Errorf("remove published temp object: %w", removeErr)
		}

		return PublishedImage{
			Digest:    digest,
			SizeBytes: sizeBytes,
			Key:       key,
		}, nil
	} else if !errors.Is(linkErr, fs.ErrExist) {
		return PublishedImage{}, fmt.Errorf("install published image %q: %w", key, linkErr)
	}

	existing, err := store.statPublishedExisting(ctx, digest)
	if err != nil {
		return PublishedImage{}, err
	}
	if err := store.root.Remove(filepath.FromSlash(tempRel)); err != nil {
		return PublishedImage{}, fmt.Errorf("remove idempotent published temp object: %w", err)
	}

	return existing, nil
}

func (store *FilesystemStore) statPublishedExisting(ctx context.Context, digest Digest) (PublishedImage, error) {
	key, err := PublishedImageKey(digest)
	if err != nil {
		return PublishedImage{}, err
	}

	file, actualDigest, sizeBytes, err := store.openAndDigest(ctx, key, "published image")
	if err != nil {
		return PublishedImage{}, err
	}
	defer closeFile(file)
	if actualDigest != digest {
		return PublishedImage{}, corruptObjectError{
			key: key,
			err: digestMismatchError{
				expected: digest,
				actual:   actualDigest,
			},
		}
	}

	return PublishedImage{
		Digest:    digest,
		SizeBytes: sizeBytes,
		Key:       key,
	}, nil
}

func (store *FilesystemStore) openAndDigest(
	ctx context.Context,
	key string,
	kind string,
) (*os.File, Digest, int64, error) {
	file, err := store.openRegularObject(key, kind)
	if err != nil {
		return nil, "", 0, err
	}

	digest, sizeBytes, err := store.copyBuffer.digest(ctx, file)
	if err != nil {
		closeFile(file)

		return nil, "", 0, fmt.Errorf("digest %s %q: %w", kind, key, err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		closeFile(file)

		return nil, "", 0, fmt.Errorf("rewind %s %q: %w", kind, key, err)
	}

	return file, digest, sizeBytes, nil
}

func (store *FilesystemStore) openRegularObject(key string, kind string) (*os.File, error) {
	info, err := store.root.Lstat(filepath.FromSlash(key))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, notFoundError{kind: kind, key: key}
		}

		return nil, fmt.Errorf("stat %s %q: %w", kind, key, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nonRegularObjectError{kind: kind, key: key}
	}

	file, err := store.root.Open(filepath.FromSlash(key))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, notFoundError{kind: kind, key: key}
		}

		return nil, fmt.Errorf("open %s %q: %w", kind, key, err)
	}
	fileInfo, err := file.Stat()
	if err != nil {
		closeFile(file)

		return nil, fmt.Errorf("stat %s %q: %w", kind, key, err)
	}
	if !fileInfo.Mode().IsRegular() {
		closeFile(file)

		return nil, nonRegularObjectError{kind: kind, key: key}
	}

	return file, nil
}

func (store *FilesystemStore) writeTempObject(
	ctx context.Context,
	dirRel string,
	namePrefix string,
	reader io.Reader,
) (string, Digest, int64, error) {
	tempRel, file, err := store.createTempObject(dirRel, namePrefix)
	if err != nil {
		return "", "", 0, err
	}
	closed := false
	defer func() {
		if !closed {
			closeFile(file)
		}
	}()

	digest, sizeBytes, err := store.copyBuffer.copyAndDigest(ctx, file, reader)
	if err != nil {
		_ = store.root.Remove(filepath.FromSlash(tempRel))

		return "", "", 0, err
	}
	if err := file.Sync(); err != nil {
		_ = store.root.Remove(filepath.FromSlash(tempRel))

		return "", "", 0, fmt.Errorf("sync temp object %q: %w", tempRel, err)
	}
	if err := file.Close(); err != nil {
		closed = true
		_ = store.root.Remove(filepath.FromSlash(tempRel))

		return "", "", 0, fmt.Errorf("close temp object %q: %w", tempRel, err)
	}
	closed = true

	return tempRel, digest, sizeBytes, nil
}

func (store *FilesystemStore) createTempObject(dirRel string, namePrefix string) (string, *os.File, error) {
	for range tempObjectNameAttempts {
		suffix, err := randomHex(tempObjectSuffixBytes)
		if err != nil {
			return "", nil, err
		}

		tempRel := path.Join(dirRel, namePrefix+suffix)
		file, err := store.root.OpenFile(
			filepath.FromSlash(tempRel),
			os.O_RDWR|os.O_CREATE|os.O_EXCL,
			filePerm,
		)
		if err == nil {
			return tempRel, file, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}

		return "", nil, fmt.Errorf("create temp object %q: %w", tempRel, err)
	}

	return "", nil, fmt.Errorf("%w: could not allocate temp object name", ErrConflict)
}

func (store *FilesystemStore) syncObjectDir(key string) error {
	dirPath := filepath.Join(store.rootDir, filepath.FromSlash(path.Dir(key)))
	dir, err := os.Open(dirPath)
	if err != nil {
		return fmt.Errorf("open object directory %q: %w", path.Dir(key), err)
	}
	defer closeFile(dir)
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync object directory %q: %w", path.Dir(key), err)
	}

	return nil
}

func (store *FilesystemStore) ensureOpen() error {
	if store == nil || store.root == nil {
		return errors.New("storage: filesystem store is not open")
	}

	return nil
}

func openUploadedImage(image UploadedImage) (*os.File, error) {
	info, err := os.Lstat(image.LocalPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, notFoundError{kind: "uploaded image", key: image.LocalPath}
		}

		return nil, fmt.Errorf("stat uploaded image %q: %w", image.LocalPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nonRegularObjectError{kind: "uploaded image", key: image.LocalPath}
	}

	file, err := os.Open(image.LocalPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, notFoundError{kind: "uploaded image", key: image.LocalPath}
		}

		return nil, fmt.Errorf("open uploaded image %q: %w", image.LocalPath, err)
	}

	return file, nil
}

func newCopyBuffer() copyBuffer {
	return copyBuffer{
		pool: sync.Pool{
			New: func() any {
				buf := make([]byte, copyBufferSize)

				return &buf
			},
		},
	}
}

func (buffer *copyBuffer) copyAndDigest(
	ctx context.Context,
	writer io.Writer,
	reader io.Reader,
) (Digest, int64, error) {
	hash := sha256.New()
	sizeBytes, err := buffer.copy(ctx, io.MultiWriter(writer, hash), reader)
	if err != nil {
		return "", 0, fmt.Errorf("copy image bytes: %w", err)
	}

	digest, err := ParseSHA256Digest(hex.EncodeToString(hash.Sum(nil)))
	if err != nil {
		return "", 0, fmt.Errorf("parse image digest: %w", err)
	}

	return digest, sizeBytes, nil
}

func (buffer *copyBuffer) digest(ctx context.Context, reader io.Reader) (Digest, int64, error) {
	hash := sha256.New()
	sizeBytes, err := buffer.copy(ctx, hash, reader)
	if err != nil {
		return "", 0, fmt.Errorf("read image bytes: %w", err)
	}

	digest, err := ParseSHA256Digest(hex.EncodeToString(hash.Sum(nil)))
	if err != nil {
		return "", 0, fmt.Errorf("parse image digest: %w", err)
	}

	return digest, sizeBytes, nil
}

func (buffer *copyBuffer) copy(ctx context.Context, writer io.Writer, reader io.Reader) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	bufPtr, ok := buffer.pool.Get().(*[]byte)
	if !ok {
		buf := make([]byte, copyBufferSize)
		bufPtr = &buf
	}
	defer buffer.pool.Put(bufPtr)

	sizeBytes, err := io.CopyBuffer(writer, reader, *bufPtr)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	return sizeBytes, nil
}

func randomHex(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate temp object suffix: %w", err)
	}

	return hex.EncodeToString(buf), nil
}

func closeFile(file *os.File) {
	_ = file.Close()
}

func closeImageReader(reader ImageReader) {
	_ = reader.Close()
}

var _ Store = (*FilesystemStore)(nil)
