package catalog

import (
	"fmt"
	"strings"
	"time"

	"github.com/meigma/imgsrv/internal/storage"
)

// ImageFormat is a directly downloadable stored image format.
type ImageFormat string

const (
	// ImageFormatQCOW2 is the only stored image format supported by v1.
	ImageFormatQCOW2 ImageFormat = "qcow2"
)

// Validate verifies that the image format is supported by v1.
func (format ImageFormat) Validate() error {
	switch format {
	case ImageFormatQCOW2:
		return nil
	default:
		return fmt.Errorf("%w: invalid image format %q", ErrInvalid, format)
	}
}

// SourceLocationKind identifies the storage adapter that owns an accepted source artifact.
type SourceLocationKind string

const (
	// SourceLocationPendingImage identifies a source artifact stored as a shared pending image.
	SourceLocationPendingImage SourceLocationKind = "pending_image"
)

// Validate verifies that the source location kind is supported by the current catalog.
func (kind SourceLocationKind) Validate() error {
	switch kind {
	case SourceLocationPendingImage:
		return nil
	default:
		return fmt.Errorf("%w: invalid source location kind %q", ErrInvalid, kind)
	}
}

// SourceLocation identifies where an accepted source artifact is stored before CAS import.
type SourceLocation struct {
	// Kind identifies the storage adapter that owns the source artifact.
	Kind SourceLocationKind

	// Value is the adapter-specific location value.
	Value string
}

// Validate verifies that the source location is complete enough to read.
func (location SourceLocation) Validate() error {
	if err := location.Kind.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(location.Value) == "" {
		return fmt.Errorf("%w: source location value is required", ErrInvalid)
	}
	if location.Kind == SourceLocationPendingImage {
		if _, err := storage.ParsePendingImageRef(location.Value); err != nil {
			return fmt.Errorf("%w: invalid pending image ref", ErrInvalid)
		}
	}

	return nil
}

// AcceptedSourceArtifact describes a source artifact accepted for a publication job.
type AcceptedSourceArtifact struct {
	// Format identifies the accepted image format.
	Format ImageFormat

	// SourceFilename is the caller-provided filename.
	SourceFilename string

	// Location identifies where the source artifact is stored before CAS import.
	Location SourceLocation

	// SourceSHA256 is the artifact digest of the staged source bytes.
	SourceSHA256 storage.Digest

	// SizeBytes is the accepted source size in bytes.
	SizeBytes int64
}

// Validate verifies that the accepted source artifact is complete enough to record.
func (source AcceptedSourceArtifact) Validate() error {
	if err := source.Format.Validate(); err != nil {
		return err
	}
	if source.SourceFilename == "" {
		return fmt.Errorf("%w: source filename is required", ErrInvalid)
	}
	if err := source.Location.Validate(); err != nil {
		return err
	}
	if err := validateDigest("source sha256", source.SourceSHA256); err != nil {
		return err
	}
	if source.SizeBytes < 0 {
		return fmt.Errorf("%w: size bytes must be non-negative", ErrInvalid)
	}

	return nil
}

// RecordPublicationSourceArtifactInput records one accepted source artifact for a publication job.
type RecordPublicationSourceArtifactInput struct {
	// JobID identifies the publication job.
	JobID JobID

	// Source is the accepted source artifact to record.
	Source AcceptedSourceArtifact
}

// Validate verifies the record-source-artifact input.
func (input RecordPublicationSourceArtifactInput) Validate() error {
	if err := input.JobID.Validate(); err != nil {
		return err
	}

	return input.Source.Validate()
}

// ImageVariantFormat describes a directly downloadable format for an image variant.
type ImageVariantFormat struct {
	// ID identifies the stored image format.
	ID ImageVariantFormatID

	// ImageVariantID identifies the logical variant this format belongs to.
	ImageVariantID ImageVariantID

	// Format is the stored image format.
	Format ImageFormat

	// BlobDigest is the CAS blob digest.
	BlobDigest storage.Digest

	// SourceSHA256 is the digest of the source upload bytes.
	SourceSHA256 storage.Digest

	// SourceFilename is the caller-provided filename for the source upload.
	SourceFilename string

	// SizeBytes is the CAS blob size in bytes.
	SizeBytes int64

	// CASPath is the remote-root-relative CAS path for direct downloads.
	CASPath string

	// PublishedAt is when the format became visible in the catalog.
	PublishedAt time.Time

	// TombstonedAt is set when the format has been deleted.
	TombstonedAt *time.Time

	// TombstoneReason explains why the format was tombstoned.
	TombstoneReason string

	// CreatedAt is when the format record was created.
	CreatedAt time.Time

	// UpdatedAt is when the format record was last changed.
	UpdatedAt time.Time
}

// Validate verifies that the image variant format is complete.
func (format ImageVariantFormat) Validate() error {
	if err := format.ID.Validate(); err != nil {
		return err
	}
	if err := format.ImageVariantID.Validate(); err != nil {
		return err
	}
	if err := format.Format.Validate(); err != nil {
		return err
	}
	if err := validateDigest("blob digest", format.BlobDigest); err != nil {
		return err
	}
	if err := validateDigest("source sha256", format.SourceSHA256); err != nil {
		return err
	}
	if format.SourceFilename == "" {
		return fmt.Errorf("%w: source filename is required", ErrInvalid)
	}
	if format.SizeBytes < 0 {
		return fmt.Errorf("%w: size bytes must be non-negative", ErrInvalid)
	}
	expectedCASPath, err := CASPathForDigest(format.BlobDigest)
	if err != nil {
		return err
	}
	if format.CASPath == "" {
		return fmt.Errorf("%w: cas path is required", ErrInvalid)
	}
	if format.CASPath != expectedCASPath {
		return fmt.Errorf("%w: cas path must match blob digest path", ErrInvalid)
	}

	return nil
}

// CASPathForDigest returns the remote-root-relative CAS path for a digest.
func CASPathForDigest(digest storage.Digest) (string, error) {
	return storage.PublishedImageKey(digest)
}

func validateDigest(name string, digest storage.Digest) error {
	if _, err := storage.ParseSHA256Digest(digest.String()); err != nil {
		return fmt.Errorf("%w: invalid %s", ErrInvalid, name)
	}

	return nil
}
