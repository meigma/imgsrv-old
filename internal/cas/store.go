package cas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sync"

	"gocloud.dev/blob"
	_ "gocloud.dev/blob/fileblob" // register explicit file:// CAS blob URLs.
)

const (
	// AlgorithmSHA256 is the only content digest algorithm supported by the v1 CAS.
	AlgorithmSHA256 = "sha256"

	digestHexLength = sha256.Size * 2
	directoryPerm   = 0o700
	filePerm        = 0o600
	copyBufferSize  = 1 << 20
)

// Config configures a CAS store.
type Config struct {
	// Dir is the root directory for imgsrv's local filesystem CAS adapter.
	//
	// The local adapter is intentionally not implemented with Go CDK fileblob:
	// imgsrv's default local path needs same-filesystem hardlink promotion,
	// fsync of file and parent directory state, and an *os.File reader so
	// net/http can retain the kernel sendfile path for large image downloads.
	Dir string

	// BlobURL is a Go CDK blob bucket URL for explicit non-default CAS storage.
	// When set, BlobURL takes precedence over Dir.
	BlobURL string
}

// Digest is a validated lowercase sha256 digest.
type Digest string

// BlobInfo describes a blob stored in CAS.
type BlobInfo struct {
	// Digest is the blob's sha256 digest.
	Digest Digest

	// RelativePath is the canonical slash-separated blob key relative to the CAS root.
	RelativePath string

	// Size is the blob size in bytes.
	Size int64
}

// BlobReader reads a stored immutable blob.
type BlobReader interface {
	io.Reader
	io.Seeker
	io.Closer
}

// Store is the application contract for immutable CAS blob storage.
type Store interface {
	// Promote copies a verified staged file into CAS without exposing mismatched content.
	Promote(ctx context.Context, sourcePath string, digest Digest) (BlobInfo, error)

	// OpenBlob opens a stored CAS blob for reading.
	OpenBlob(ctx context.Context, digest Digest) (BlobReader, BlobInfo, error)

	// Stat returns metadata for a stored CAS blob.
	Stat(ctx context.Context, digest Digest) (BlobInfo, error)

	// Close releases store resources.
	Close() error
}

type copyBuffer struct {
	pool sync.Pool
}

// Open opens a CAS store.
//
// When Config.BlobURL is set, Open uses the Go CDK blob adapter. Otherwise it
// opens imgsrv's custom local filesystem adapter rooted at Config.Dir. The
// custom local adapter exists because Go CDK's generic filesystem driver does
// not preserve imgsrv's local durability and sendfile requirements.
func Open(ctx context.Context, config Config) (Store, error) {
	if config.BlobURL != "" {
		bucket, err := blob.OpenBucket(ctx, config.BlobURL)
		if err != nil {
			return nil, fmt.Errorf("open cas blob bucket %q: %w", config.BlobURL, err)
		}

		return newBlobStore(bucket), nil
	}

	return openLocalStore(config.Dir)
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

	return Digest(value), nil
}

// BlobPath returns the canonical slash-separated path for a digest relative to the CAS root.
func BlobPath(digest Digest) (string, error) {
	if err := validateDigest(digest); err != nil {
		return "", err
	}

	return path.Join(AlgorithmSHA256, digest.Shard(), digest.String()), nil
}

// String returns the digest as lowercase hex.
func (digest Digest) String() string {
	return string(digest)
}

// Shard returns the first two digest characters used as the shard directory.
func (digest Digest) Shard() string {
	return digest.String()[:2]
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

func validateDigest(digest Digest) error {
	_, err := ParseSHA256Digest(digest.String())

	return err
}

func isLowerHex(char rune) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f'
}

// verifyReader reads from reader, hashes it with sha256, and returns the size
// or a digest mismatch error. Hashing uses a pooled 1 MiB scratch buffer so
// multi-MiB blobs do not pay the [io.Copy] default 32 KiB syscall tax.
func (buffer *copyBuffer) verifyReader(reader io.Reader, digest Digest) (int64, error) {
	hash := sha256.New()

	size, err := buffer.copy(hash, reader)
	if err != nil {
		return 0, fmt.Errorf("read cas blob: %w", err)
	}

	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != digest.String() {
		return 0, digestMismatchError{expected: digest.String(), actual: actual}
	}

	return size, nil
}

func (buffer *copyBuffer) copy(writer io.Writer, reader io.Reader) (int64, error) {
	bufPtr, ok := buffer.pool.Get().(*[]byte)
	if !ok {
		buf := make([]byte, copyBufferSize)
		bufPtr = &buf
	}
	defer buffer.pool.Put(bufPtr)

	return io.CopyBuffer(writer, reader, *bufPtr)
}

func rejectStagedSymlink(sourcePath string) error {
	info, err := os.Lstat(sourcePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return notFoundPathError{path: sourcePath}
		}

		return fmt.Errorf("stat staged blob %q: %w", sourcePath, err)
	}
	if !info.Mode().IsRegular() {
		return nonRegularError{path: sourcePath}
	}

	return nil
}

func removePromotedSource(sourcePath string) error {
	if err := os.Remove(sourcePath); err != nil {
		return fmt.Errorf("remove promoted source blob %q: %w", sourcePath, err)
	}

	return nil
}

func closeBlob(reader BlobReader) {
	_ = reader.Close()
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
