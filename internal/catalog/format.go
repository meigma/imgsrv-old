package catalog

import (
	"fmt"
	"path"
	"path/filepath"
	"time"

	"github.com/meigma/imgsrv/internal/cas"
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

// PublicationJobUpload describes a staged format upload associated with a publication job.
type PublicationJobUpload struct {
	// Format identifies the staged image format.
	Format ImageFormat

	// SourceFilename is the caller-provided filename.
	SourceFilename string

	// StagingPath is the service-owned staged file path.
	StagingPath string

	// SourceSHA256 is the artifact digest of the staged source bytes.
	SourceSHA256 cas.Digest

	// SizeBytes is the staged upload size in bytes.
	SizeBytes int64
}

// Validate verifies that the staged upload is complete enough to record.
func (upload PublicationJobUpload) Validate() error {
	if err := upload.Format.Validate(); err != nil {
		return err
	}
	if upload.SourceFilename == "" {
		return fmt.Errorf("%w: source filename is required", ErrInvalid)
	}
	if upload.StagingPath == "" {
		return fmt.Errorf("%w: staging path is required", ErrInvalid)
	}
	if err := validateDigest("source sha256", upload.SourceSHA256); err != nil {
		return err
	}
	if upload.SizeBytes < 0 {
		return fmt.Errorf("%w: size bytes must be non-negative", ErrInvalid)
	}

	return nil
}

// RecordPublicationJobUploadInput records one staged format upload for a publication job.
type RecordPublicationJobUploadInput struct {
	// JobID identifies the publication job.
	JobID JobID

	// Upload is the staged format upload to record.
	Upload PublicationJobUpload
}

// Validate verifies the record-upload input.
func (input RecordPublicationJobUploadInput) Validate() error {
	if err := input.JobID.Validate(); err != nil {
		return err
	}

	return input.Upload.Validate()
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
	BlobDigest cas.Digest

	// SourceSHA256 is the digest of the source upload bytes.
	SourceSHA256 cas.Digest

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
func CASPathForDigest(digest cas.Digest) (string, error) {
	relativePath, err := cas.BlobPath(digest)
	if err != nil {
		return "", err
	}

	return path.Join("cas", filepath.ToSlash(relativePath)), nil
}

func validateDigest(name string, digest cas.Digest) error {
	if _, err := cas.ParseSHA256Digest(digest.String()); err != nil {
		return fmt.Errorf("%w: invalid %s", ErrInvalid, name)
	}

	return nil
}
