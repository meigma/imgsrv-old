package catalog

import (
	"fmt"
	"time"

	"github.com/meigma/imgsrv/internal/storage"
)

// IncusMaterialization describes an Incus simplestreams projection for a qcow2 format.
type IncusMaterialization struct {
	// ID identifies the Incus materialization.
	ID IncusMaterializationID

	// ImageFormatID identifies the qcow2 format this materialization exposes.
	ImageFormatID ImageVariantFormatID

	// MetadataBlobDigest is the CAS blob digest for the generated Incus metadata tarball.
	MetadataBlobDigest storage.Digest

	// MetadataSourceSHA256 is the digest of the generated Incus metadata tarball bytes.
	MetadataSourceSHA256 storage.Digest

	// MetadataSizeBytes is the generated Incus metadata tarball size in bytes.
	MetadataSizeBytes int64

	// MetadataCASPath is the remote-root-relative CAS path for the generated metadata tarball.
	MetadataCASPath string

	// SimplestreamsArchitecture is the normalized architecture emitted to simplestreams.
	SimplestreamsArchitecture string

	// SimplestreamsSerial is the serial emitted to simplestreams.
	SimplestreamsSerial string

	// SimplestreamsProductKey is the product key emitted to simplestreams.
	SimplestreamsProductKey string

	// IncusFingerprint is the Incus fingerprint derived from metadata plus qcow2 bytes.
	IncusFingerprint string

	// PublishedAt is when the materialization became visible in the catalog.
	PublishedAt time.Time

	// TombstonedAt is set when the materialization has been deleted.
	TombstonedAt *time.Time

	// TombstoneReason explains why the materialization was tombstoned.
	TombstoneReason string

	// CreatedAt is when the materialization record was created.
	CreatedAt time.Time

	// UpdatedAt is when the materialization record was last changed.
	UpdatedAt time.Time
}

// Validate verifies that the Incus materialization is complete.
func (materialization IncusMaterialization) Validate() error {
	if err := materialization.ID.Validate(); err != nil {
		return err
	}
	if err := materialization.ImageFormatID.Validate(); err != nil {
		return err
	}
	if err := validateDigest("metadata blob digest", materialization.MetadataBlobDigest); err != nil {
		return err
	}
	if err := validateDigest("metadata source sha256", materialization.MetadataSourceSHA256); err != nil {
		return err
	}
	if materialization.MetadataSizeBytes < 0 {
		return fmt.Errorf("%w: metadata size bytes must be non-negative", ErrInvalid)
	}
	expectedCASPath, err := CASPathForDigest(materialization.MetadataBlobDigest)
	if err != nil {
		return err
	}
	if materialization.MetadataCASPath == "" {
		return fmt.Errorf("%w: metadata cas path is required", ErrInvalid)
	}
	if materialization.MetadataCASPath != expectedCASPath {
		return fmt.Errorf("%w: metadata cas path must match metadata blob digest path", ErrInvalid)
	}
	if materialization.SimplestreamsArchitecture == "" {
		return fmt.Errorf("%w: simplestreams architecture is required", ErrInvalid)
	}
	if materialization.SimplestreamsSerial == "" {
		return fmt.Errorf("%w: simplestreams serial is required", ErrInvalid)
	}
	if materialization.SimplestreamsProductKey == "" {
		return fmt.Errorf("%w: simplestreams product key is required", ErrInvalid)
	}
	if materialization.IncusFingerprint == "" {
		return fmt.Errorf("%w: incus fingerprint is required", ErrInvalid)
	}

	return nil
}
