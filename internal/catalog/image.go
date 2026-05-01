package catalog

import (
	"fmt"
	"time"
)

const (
	// ImageTypeVirtualMachine is the only image type supported by v1.
	ImageTypeVirtualMachine = "virtual-machine"

	requiredSplitVMArtifactCount = 2
)

// ImageVersion describes a durable immutable image version.
type ImageVersion struct {
	// ID identifies the image version.
	ID ImageID

	// Identity is the immutable publisher-facing identity.
	Identity Identity

	// SimplestreamsArchitecture is the normalized architecture emitted to simplestreams.
	SimplestreamsArchitecture string

	// OS is the optional operating system label.
	OS string

	// Release is the optional OS release value.
	Release string

	// ReleaseTitle is the optional display title for the release.
	ReleaseTitle string

	// Description is the optional image description.
	Description string

	// ImageType is the catalog image type.
	ImageType string

	// SimplestreamsSerial is the serial emitted to simplestreams.
	SimplestreamsSerial string

	// SimplestreamsProductKey is the product key emitted to simplestreams.
	SimplestreamsProductKey string

	// IncusFingerprint is the Incus fingerprint derived from image artifacts.
	IncusFingerprint string

	// PublishedAt is when the image became visible in the catalog.
	PublishedAt time.Time

	// TombstonedAt is set when the image version has been deleted.
	TombstonedAt *time.Time

	// TombstoneReason explains why the image was tombstoned.
	TombstoneReason string

	// CreatedAt is when the image record was created.
	CreatedAt time.Time

	// UpdatedAt is when the image record was last changed.
	UpdatedAt time.Time

	// Artifacts are the artifacts attached to the image.
	Artifacts []ImageArtifact

	// Aliases are current aliases targeting the image.
	Aliases []Alias
}

// ValidateForPublication verifies that the image version can be inserted by a publication transaction.
func (image ImageVersion) ValidateForPublication() error {
	if err := image.ID.Validate(); err != nil {
		return err
	}
	if err := image.Identity.Validate(); err != nil {
		return err
	}
	if image.SimplestreamsArchitecture == "" {
		return fmt.Errorf("%w: simplestreams architecture is required", ErrInvalid)
	}
	if image.ImageType != ImageTypeVirtualMachine {
		return fmt.Errorf("%w: invalid image type %q", ErrInvalid, image.ImageType)
	}
	if image.SimplestreamsSerial == "" {
		return fmt.Errorf("%w: simplestreams serial is required", ErrInvalid)
	}
	if image.SimplestreamsProductKey == "" {
		return fmt.Errorf("%w: simplestreams product key is required", ErrInvalid)
	}
	if image.IncusFingerprint == "" {
		return fmt.Errorf("%w: incus fingerprint is required", ErrInvalid)
	}

	return nil
}

// CompletePublicationInput commits a verified publication into visible catalog state.
type CompletePublicationInput struct {
	// JobID identifies the publication job to complete.
	JobID JobID

	// Image is the image version being published.
	Image ImageVersion

	// Artifacts are the CAS-backed artifacts for the image.
	Artifacts []ImageArtifact

	// Aliases are aliases to attach to the image.
	Aliases []AliasAssignment

	// CompletedAt is the caller-supplied completion timestamp.
	CompletedAt time.Time
}

// Validate verifies that the publication completion input is complete.
func (input CompletePublicationInput) Validate() error {
	if err := input.JobID.Validate(); err != nil {
		return err
	}
	if err := input.Image.ValidateForPublication(); err != nil {
		return err
	}
	if err := validatePublicationArtifacts(input.Artifacts); err != nil {
		return err
	}
	if err := validatePublicationAliases(input.Image.Identity, input.Aliases); err != nil {
		return err
	}
	if input.CompletedAt.IsZero() {
		return fmt.Errorf("%w: completed at is required", ErrInvalid)
	}

	return nil
}

func validatePublicationArtifacts(artifacts []ImageArtifact) error {
	if len(artifacts) != requiredSplitVMArtifactCount {
		return fmt.Errorf("%w: split VM publication requires exactly two image artifacts", ErrInvalid)
	}

	artifactTypes := make(map[ArtifactType]struct{}, len(artifacts))
	for _, artifact := range artifacts {
		if err := artifact.Validate(); err != nil {
			return err
		}
		if _, ok := artifactTypes[artifact.Type]; ok {
			return fmt.Errorf("%w: duplicate image artifact type %q", ErrInvalid, artifact.Type)
		}
		artifactTypes[artifact.Type] = struct{}{}
	}

	return requireSplitVMArtifactTypes(artifactTypes)
}

func requireSplitVMArtifactTypes(artifactTypes map[ArtifactType]struct{}) error {
	for _, artifactType := range []ArtifactType{ArtifactIncusMetadata, ArtifactRootDisk} {
		if _, ok := artifactTypes[artifactType]; !ok {
			return fmt.Errorf("%w: split VM publication requires artifact type %q", ErrInvalid, artifactType)
		}
	}

	return nil
}

func validatePublicationAliases(identity Identity, aliases []AliasAssignment) error {
	seenAliases := make(map[string]struct{}, len(aliases))
	hasVersionAlias := false
	versionAlias := identity.VersionAlias()
	for _, alias := range aliases {
		if err := alias.Validate(); err != nil {
			return err
		}
		if _, ok := seenAliases[alias.Name]; ok {
			return fmt.Errorf("%w: duplicate alias %q", ErrInvalid, alias.Name)
		}
		seenAliases[alias.Name] = struct{}{}
		if alias.Name == versionAlias && alias.Type == AliasVersion {
			hasVersionAlias = true
		}
	}
	if !hasVersionAlias {
		return fmt.Errorf("%w: publication requires version alias %q", ErrInvalid, versionAlias)
	}

	return nil
}
