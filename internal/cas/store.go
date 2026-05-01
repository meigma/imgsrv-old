package cas

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

const (
	// AlgorithmSHA256 is the only content digest algorithm supported by the v1 CAS.
	AlgorithmSHA256 = "sha256"

	digestHexLength = sha256.Size * 2
	directoryPerm   = 0o700
	filePerm        = 0o600
	hashBufferSize  = 1 << 20
)

// Config configures a filesystem-backed CAS store.
type Config struct {
	// Dir is the root directory that contains algorithm-specific blob trees.
	Dir string
}

// Digest is a validated lowercase sha256 digest.
type Digest string

// BlobInfo describes a blob stored in CAS.
type BlobInfo struct {
	// Digest is the blob's sha256 digest.
	Digest Digest

	// RelativePath is the blob path relative to the CAS root.
	RelativePath string

	// Size is the blob size in bytes.
	Size int64
}

// Store owns filesystem access to immutable CAS blobs.
type Store struct {
	dir        string
	root       *os.Root
	hashBuffer sync.Pool
}

// Open opens or creates a filesystem-backed CAS store.
func Open(config Config) (*Store, error) {
	if config.Dir == "" {
		return nil, errors.New("cas directory is required")
	}
	if err := os.MkdirAll(filepath.Join(config.Dir, AlgorithmSHA256), directoryPerm); err != nil {
		return nil, fmt.Errorf("prepare cas directory %q: %w", config.Dir, err)
	}

	root, err := os.OpenRoot(config.Dir)
	if err != nil {
		return nil, fmt.Errorf("open cas root %q: %w", config.Dir, err)
	}

	return &Store{
		dir:  config.Dir,
		root: root,
		hashBuffer: sync.Pool{
			New: func() any {
				buf := make([]byte, hashBufferSize)

				return &buf
			},
		},
	}, nil
}

// ParseSHA256Digest validates a lowercase hex sha256 digest.
func ParseSHA256Digest(value string) (Digest, error) {
	if len(value) != digestHexLength {
		return "", invalidDigestError{value: value}
	}
	for _, char := range value {
		if !isLowerHex(char) {
			return "", invalidDigestError{value: value}
		}
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", invalidDigestError{value: value}
	}

	return Digest(value), nil
}

// BlobPath returns the path for a digest relative to the CAS root.
func BlobPath(digest Digest) (string, error) {
	if err := validateDigest(digest); err != nil {
		return "", err
	}

	return filepath.Join(AlgorithmSHA256, digest.Shard(), digest.String()), nil
}

// String returns the digest as lowercase hex.
func (digest Digest) String() string {
	return string(digest)
}

// Shard returns the first two digest characters used as the shard directory.
func (digest Digest) Shard() string {
	return digest.String()[:2]
}

// Close releases the CAS root handle.
func (store *Store) Close() error {
	if store == nil || store.root == nil {
		return nil
	}

	err := store.root.Close()
	store.root = nil

	return err
}

// Promote moves a verified staged file into CAS without overwriting an existing blob.
//
// The staged file is opened once and hashed, fchmod'd, and fsynced through the
// resulting descriptor; only the final [os.Link] re-resolves sourcePath. A
// residual TOCTOU window therefore exists between hash and link if anything
// other than the service can write to the staging directory. Callers must keep
// staging service-private (mode 0700, owned by the service uid).
func (store *Store) Promote(sourcePath string, digest Digest) (BlobInfo, error) {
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

	if _, err := store.verifyReader(file, digest); err != nil {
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

// OpenBlob opens a stored CAS blob for reading.
func (store *Store) OpenBlob(digest Digest) (*os.File, error) {
	if err := store.ensureOpen(); err != nil {
		return nil, err
	}
	if err := validateDigest(digest); err != nil {
		return nil, err
	}

	relativePath, err := BlobPath(digest)
	if err != nil {
		return nil, err
	}

	file, err := store.root.Open(relativePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, notFoundError{digest: digest}
		}

		return nil, fmt.Errorf("open cas blob %q: %w", relativePath, err)
	}

	info, err := file.Stat()
	if err != nil {
		closeFile(file)

		return nil, fmt.Errorf("stat cas blob %q: %w", relativePath, err)
	}
	if !info.Mode().IsRegular() {
		closeFile(file)

		return nil, nonRegularError{path: relativePath}
	}

	return file, nil
}

// Stat returns metadata for a stored CAS blob.
func (store *Store) Stat(digest Digest) (BlobInfo, error) {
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

	info, err := store.root.Stat(relativePath)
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

// IsNotFound reports whether err means a blob does not exist.
func IsNotFound(err error) bool {
	var notFound notFoundError

	return errors.As(err, &notFound)
}

// IsNonRegular reports whether err means a blob path is not a regular file.
func IsNonRegular(err error) bool {
	var nonRegular nonRegularError

	return errors.As(err, &nonRegular)
}

// IsInvalidDigest reports whether err means a digest was not canonical sha256 hex.
func IsInvalidDigest(err error) bool {
	var invalid invalidDigestError

	return errors.As(err, &invalid)
}

func (store *Store) ensureOpen() error {
	if store == nil || store.root == nil {
		return errors.New("cas store is not open")
	}

	return nil
}

func validateDigest(digest Digest) error {
	_, err := ParseSHA256Digest(digest.String())

	return err
}

func isLowerHex(char rune) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f'
}

func (store *Store) installFile(sourcePath string, digest Digest, size int64) (BlobInfo, error) {
	relativePath, err := BlobPath(digest)
	if err != nil {
		return BlobInfo{}, err
	}

	shardRel := filepath.Join(AlgorithmSHA256, digest.Shard())
	if err := store.root.MkdirAll(shardRel, directoryPerm); err != nil {
		return BlobInfo{}, fmt.Errorf("prepare cas shard %q: %w", shardRel, err)
	}

	targetPath := filepath.Join(store.dir, relativePath)
	linkErr := os.Link(sourcePath, targetPath)
	if linkErr == nil {
		// fsync the shard directory so the new dirent survives a crash; the
		// staged file's data is already durable from Promote's file.Sync.
		// macOS treats this as a no-op; Linux requires it for dirent durability.
		if err := syncDir(filepath.Dir(targetPath)); err != nil {
			return BlobInfo{}, err
		}
		if removeErr := os.Remove(sourcePath); removeErr != nil {
			return BlobInfo{}, fmt.Errorf("remove promoted source blob %q: %w", sourcePath, removeErr)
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

func (store *Store) verifyExisting(digest Digest) (BlobInfo, error) {
	file, err := store.OpenBlob(digest)
	if err != nil {
		return BlobInfo{}, err
	}
	defer closeFile(file)

	size, err := store.verifyReader(file, digest)
	if err != nil {
		return BlobInfo{}, corruptBlobError{digest: digest, err: err}
	}

	relativePath, err := BlobPath(digest)
	if err != nil {
		return BlobInfo{}, err
	}

	return BlobInfo{
		Digest:       digest,
		RelativePath: relativePath,
		Size:         size,
	}, nil
}

// verifyReader reads from reader, hashes it with sha256, and returns the size
// or a digest mismatch error. Hashing uses a pooled 1 MiB scratch buffer so
// multi-MiB blobs do not pay the [io.Copy] default 32 KiB syscall tax.
func (store *Store) verifyReader(reader io.Reader, digest Digest) (int64, error) {
	hash := sha256.New()

	bufPtr, ok := store.hashBuffer.Get().(*[]byte)
	if !ok {
		buf := make([]byte, hashBufferSize)
		bufPtr = &buf
	}
	defer store.hashBuffer.Put(bufPtr)

	size, err := io.CopyBuffer(hash, reader, *bufPtr)
	if err != nil {
		return 0, fmt.Errorf("read cas blob: %w", err)
	}

	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != digest.String() {
		return 0, digestMismatchError{expected: digest.String(), actual: actual}
	}

	return size, nil
}

func rejectStagedSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return notFoundPathError{path: path}
		}

		return fmt.Errorf("stat staged blob %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nonRegularError{path: path}
	}

	return nil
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

func closeFile(file *os.File) {
	_ = file.Close()
}

type invalidDigestError struct {
	value string
}

func (err invalidDigestError) Error() string {
	return fmt.Sprintf("invalid sha256 digest %q", err.value)
}

type digestMismatchError struct {
	expected string
	actual   string
}

func (err digestMismatchError) Error() string {
	return fmt.Sprintf("digest mismatch: expected %s, got %s", err.expected, err.actual)
}

type notFoundError struct {
	digest Digest
}

func (err notFoundError) Error() string {
	return fmt.Sprintf("cas blob %s not found", err.digest)
}

type notFoundPathError struct {
	path string
}

func (err notFoundPathError) Error() string {
	return fmt.Sprintf("blob path %q not found", err.path)
}

type nonRegularError struct {
	path string
}

func (err nonRegularError) Error() string {
	return fmt.Sprintf("blob path %q is not a regular file", err.path)
}

type corruptBlobError struct {
	digest Digest
	err    error
}

func (err corruptBlobError) Error() string {
	return fmt.Sprintf("existing cas blob %s is corrupt: %v", err.digest, err.err)
}

func (err corruptBlobError) Unwrap() error {
	return err.err
}
