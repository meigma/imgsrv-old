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

// ImageVariant describes a concrete immutable Incus image variant.
type ImageVariant struct {
	// ID identifies the concrete image variant.
	ID ImageVariantID

	// ReleaseVersionID identifies the logical release version this variant belongs to.
	ReleaseVersionID ReleaseVersionID

	// Identity is the immutable publisher-facing variant identity.
	Identity VariantIdentity

	// SimplestreamsArchitecture is the normalized architecture emitted to simplestreams.
	SimplestreamsArchitecture string

	// OSRelease is the optional operating system release value emitted to simplestreams.
	OSRelease string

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

	// PublishedAt is when the image variant became visible in the catalog.
	PublishedAt time.Time

	// TombstonedAt is set when the image variant has been deleted.
	TombstonedAt *time.Time

	// TombstoneReason explains why the image variant was tombstoned.
	TombstoneReason string

	// CreatedAt is when the image variant record was created.
	CreatedAt time.Time

	// UpdatedAt is when the image variant record was last changed.
	UpdatedAt time.Time

	// Artifacts are the artifacts attached to the image variant.
	Artifacts []ImageArtifact

	// Aliases are current release-version aliases targeting the owning release version.
	Aliases []Alias
}

// ValidateForPublication verifies that the image variant can be inserted by a publication transaction.
func (variant ImageVariant) ValidateForPublication() error {
	if err := variant.ID.Validate(); err != nil {
		return err
	}
	if err := variant.ReleaseVersionID.Validate(); err != nil {
		return err
	}
	if err := variant.Identity.Validate(); err != nil {
		return err
	}
	if variant.SimplestreamsArchitecture == "" {
		return fmt.Errorf("%w: simplestreams architecture is required", ErrInvalid)
	}
	if variant.ImageType != ImageTypeVirtualMachine {
		return fmt.Errorf("%w: invalid image type %q", ErrInvalid, variant.ImageType)
	}
	if variant.SimplestreamsSerial == "" {
		return fmt.Errorf("%w: simplestreams serial is required", ErrInvalid)
	}
	if variant.SimplestreamsProductKey == "" {
		return fmt.Errorf("%w: simplestreams product key is required", ErrInvalid)
	}
	if variant.IncusFingerprint == "" {
		return fmt.Errorf("%w: incus fingerprint is required", ErrInvalid)
	}

	return nil
}

// CompletePublicationInput commits verified publication work into visible catalog state.
type CompletePublicationInput struct {
	// JobID identifies the publication job to complete.
	JobID JobID

	// Release is the release line being published.
	Release Release

	// ReleaseVersion is the logical release version being published.
	ReleaseVersion ReleaseVersion

	// Variant is the concrete image variant being published.
	Variant ImageVariant

	// Artifacts are the CAS-backed artifacts for the image variant.
	Artifacts []ImageArtifact

	// Aliases are release-version aliases to attach to the release version.
	Aliases []AliasAssignment

	// CompletedAt is the caller-supplied completion timestamp.
	CompletedAt time.Time
}

// Validate verifies that the publication completion input is complete.
func (input CompletePublicationInput) Validate() error {
	if err := input.JobID.Validate(); err != nil {
		return err
	}
	if err := input.Release.Validate(); err != nil {
		return err
	}
	if err := input.ReleaseVersion.Validate(); err != nil {
		return err
	}
	if input.ReleaseVersion.ReleaseID != input.Release.ID {
		return fmt.Errorf("%w: release version must belong to release", ErrInvalid)
	}
	if err := input.Variant.ValidateForPublication(); err != nil {
		return err
	}
	if input.Variant.ReleaseVersionID != input.ReleaseVersion.ID {
		return fmt.Errorf("%w: image variant must belong to release version", ErrInvalid)
	}
	if input.Variant.Identity.ReleaseName != input.Release.Name {
		return fmt.Errorf("%w: variant release name does not match release", ErrInvalid)
	}
	if input.Variant.Identity.Version != input.ReleaseVersion.Version {
		return fmt.Errorf("%w: variant version does not match release version", ErrInvalid)
	}
	if err := validatePublicationArtifacts(input.Artifacts); err != nil {
		return err
	}
	if err := validatePublicationAliases(input.Variant.Identity, input.Aliases); err != nil {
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

func validatePublicationAliases(identity VariantIdentity, aliases []AliasAssignment) error {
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
