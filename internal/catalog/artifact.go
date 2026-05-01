package catalog

import (
	"fmt"
	"path"
	"path/filepath"

	"github.com/meigma/imgsrv/internal/cas"
)

// ArtifactType identifies the role an artifact plays in a split Incus image.
type ArtifactType string

const (
	// ArtifactIncusMetadata is the Incus metadata tarball.
	ArtifactIncusMetadata ArtifactType = "incus_metadata"

	// ArtifactRootDisk is the VM root disk.
	ArtifactRootDisk ArtifactType = "root_disk"
)

// Validate verifies that the artifact type is supported by v1.
func (artifactType ArtifactType) Validate() error {
	switch artifactType {
	case ArtifactIncusMetadata, ArtifactRootDisk:
		return nil
	default:
		return fmt.Errorf("%w: invalid artifact type %q", ErrInvalid, artifactType)
	}
}

// JobArtifact describes a staged artifact associated with a publication job.
type JobArtifact struct {
	// Type identifies the artifact role.
	Type ArtifactType

	// SourceFilename is the caller-provided filename.
	SourceFilename string

	// StagingPath is the service-owned staged file path.
	StagingPath string

	// SourceSHA256 is the artifact digest of the staged source bytes.
	SourceSHA256 cas.Digest

	// SizeBytes is the artifact size in bytes.
	SizeBytes int64
}

// Validate verifies that the staged artifact is complete enough to record.
func (artifact JobArtifact) Validate() error {
	if err := artifact.Type.Validate(); err != nil {
		return err
	}
	if artifact.SourceFilename == "" {
		return fmt.Errorf("%w: source filename is required", ErrInvalid)
	}
	if artifact.StagingPath == "" {
		return fmt.Errorf("%w: staging path is required", ErrInvalid)
	}
	if err := validateDigest("source sha256", artifact.SourceSHA256); err != nil {
		return err
	}
	if artifact.SizeBytes < 0 {
		return fmt.Errorf("%w: size bytes must be non-negative", ErrInvalid)
	}

	return nil
}

// RecordJobArtifactInput records one staged artifact for a publication job.
type RecordJobArtifactInput struct {
	// JobID identifies the publication job.
	JobID JobID

	// Artifact is the staged artifact to record.
	Artifact JobArtifact
}

// Validate verifies the record-artifact input.
func (input RecordJobArtifactInput) Validate() error {
	if err := input.JobID.Validate(); err != nil {
		return err
	}

	return input.Artifact.Validate()
}

// ImageArtifact describes an artifact attached to a published image version.
type ImageArtifact struct {
	// Type identifies the artifact role.
	Type ArtifactType

	// BlobDigest is the CAS blob digest.
	BlobDigest cas.Digest

	// SourceSHA256 is the digest of the source artifact bytes.
	SourceSHA256 cas.Digest

	// SizeBytes is the CAS blob size in bytes.
	SizeBytes int64

	// CASPath is the remote-root-relative CAS path used by simplestreams.
	CASPath string

	// SimplestreamsItemName is the item key emitted in images.json.
	SimplestreamsItemName string

	// SimplestreamsFType is the simplestreams file type.
	SimplestreamsFType string
}

// Validate verifies that the published image artifact is complete.
func (artifact ImageArtifact) Validate() error {
	if err := artifact.Type.Validate(); err != nil {
		return err
	}
	if err := validateDigest("blob digest", artifact.BlobDigest); err != nil {
		return err
	}
	if err := validateDigest("source sha256", artifact.SourceSHA256); err != nil {
		return err
	}
	if artifact.SizeBytes < 0 {
		return fmt.Errorf("%w: size bytes must be non-negative", ErrInvalid)
	}
	expectedCASPath, err := CASPathForDigest(artifact.BlobDigest)
	if err != nil {
		return err
	}
	if artifact.CASPath == "" {
		return fmt.Errorf("%w: cas path is required", ErrInvalid)
	}
	if artifact.CASPath != expectedCASPath {
		return fmt.Errorf("%w: cas path must match blob digest path", ErrInvalid)
	}
	if artifact.SimplestreamsItemName == "" {
		return fmt.Errorf("%w: simplestreams item name is required", ErrInvalid)
	}
	if artifact.SimplestreamsFType == "" {
		return fmt.Errorf("%w: simplestreams ftype is required", ErrInvalid)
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
