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
)

const (
	// AlgorithmSHA256 is the only content digest algorithm supported by the v1 CAS.
	AlgorithmSHA256 = "sha256"

	digestHexLength = sha256.Size * 2
	directoryPerm   = 0o700
	filePerm        = 0o600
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
	dir  string
	root *os.Root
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

// Put stores reader content under digest when the bytes match the expected digest.
func (store *Store) Put(digest Digest, reader io.Reader) (BlobInfo, error) {
	if err := store.ensureOpen(); err != nil {
		return BlobInfo{}, err
	}
	if err := validateDigest(digest); err != nil {
		return BlobInfo{}, err
	}

	tempPath, size, err := store.writeTemp(digest, reader)
	if err != nil {
		return BlobInfo{}, err
	}

	info, err := store.installFile(tempPath, digest, size)
	if err != nil {
		removeTemp(tempPath)

		return BlobInfo{}, err
	}

	return info, nil
}

// Promote moves a verified staged file into CAS without overwriting an existing blob.
func (store *Store) Promote(sourcePath string, digest Digest) (BlobInfo, error) {
	if err := store.ensureOpen(); err != nil {
		return BlobInfo{}, err
	}
	if err := validateDigest(digest); err != nil {
		return BlobInfo{}, err
	}

	info, err := statRegular(sourcePath)
	if err != nil {
		return BlobInfo{}, err
	}
	if _, err := verifyFile(sourcePath, digest); err != nil {
		return BlobInfo{}, err
	}
	if err := os.Chmod(sourcePath, filePerm); err != nil {
		return BlobInfo{}, fmt.Errorf("set staged blob permissions %q: %w", sourcePath, err)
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

func (store *Store) writeTemp(digest Digest, reader io.Reader) (string, int64, error) {
	shardDir := filepath.Join(store.dir, AlgorithmSHA256, digest.Shard())
	if err := os.MkdirAll(shardDir, directoryPerm); err != nil {
		return "", 0, fmt.Errorf("prepare cas shard directory %q: %w", shardDir, err)
	}

	tempFile, err := os.CreateTemp(shardDir, ".tmp-"+digest.String()+"-")
	if err != nil {
		return "", 0, fmt.Errorf("create temporary cas blob: %w", err)
	}
	tempPath := tempFile.Name()

	size, copyErr := hashToFile(reader, tempFile, digest)
	closeErr := tempFile.Close()
	if copyErr != nil {
		removeTemp(tempPath)

		return "", 0, copyErr
	}
	if closeErr != nil {
		removeTemp(tempPath)

		return "", 0, fmt.Errorf("close temporary cas blob %q: %w", tempPath, closeErr)
	}
	if err := os.Chmod(tempPath, filePerm); err != nil {
		removeTemp(tempPath)

		return "", 0, fmt.Errorf("set temporary cas blob permissions %q: %w", tempPath, err)
	}

	return tempPath, size, nil
}

func (store *Store) installFile(sourcePath string, digest Digest, size int64) (BlobInfo, error) {
	relativePath, err := BlobPath(digest)
	if err != nil {
		return BlobInfo{}, err
	}

	targetPath := filepath.Join(store.dir, relativePath)
	if err := os.MkdirAll(filepath.Dir(targetPath), directoryPerm); err != nil {
		return BlobInfo{}, fmt.Errorf("prepare cas target directory %q: %w", filepath.Dir(targetPath), err)
	}

	linkErr := os.Link(sourcePath, targetPath)
	if linkErr == nil {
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

	size, err := verifyReader(file, digest)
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

func hashToFile(reader io.Reader, writer io.Writer, digest Digest) (int64, error) {
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(writer, hash), reader)
	if err != nil {
		return 0, fmt.Errorf("write temporary cas blob: %w", err)
	}

	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != digest.String() {
		return 0, digestMismatchError{expected: digest.String(), actual: actual}
	}

	return size, nil
}

func verifyFile(path string, digest Digest) (int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("open staged blob %q: %w", path, err)
	}
	defer closeFile(file)

	return verifyReader(file, digest)
}

func verifyReader(reader io.Reader, digest Digest) (int64, error) {
	hash := sha256.New()
	size, err := io.Copy(hash, reader)
	if err != nil {
		return 0, fmt.Errorf("read cas blob: %w", err)
	}

	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != digest.String() {
		return 0, digestMismatchError{expected: digest.String(), actual: actual}
	}

	return size, nil
}

func statRegular(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, notFoundPathError{path: path}
		}

		return nil, fmt.Errorf("stat staged blob %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nonRegularError{path: path}
	}

	return info, nil
}

func removeTemp(path string) {
	if path == "" {
		return
	}

	_ = os.Remove(path)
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
