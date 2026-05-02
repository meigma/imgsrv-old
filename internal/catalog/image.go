package catalog

import (
	"fmt"
	"time"
)

// ImageVariant describes a logical immutable image variant.
type ImageVariant struct {
	// ID identifies the concrete image variant.
	ID ImageVariantID

	// ReleaseVersionID identifies the logical release version this variant belongs to.
	ReleaseVersionID ReleaseVersionID

	// Identity is the immutable publisher-facing variant identity.
	Identity VariantIdentity

	// OSRelease is the optional operating system release value emitted to simplestreams.
	OSRelease string

	// Description is the optional image description.
	Description string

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

	// Formats are directly downloadable stored formats attached to the image variant.
	Formats []ImageVariantFormat

	// IncusMaterializations are Incus projections attached to stored formats.
	IncusMaterializations []IncusMaterialization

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

	// Format is the CAS-backed directly downloadable format for the image variant.
	Format ImageVariantFormat

	// IncusMaterialization is the optional Incus projection for the uploaded format.
	IncusMaterialization *IncusMaterialization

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
	if err := input.Format.Validate(); err != nil {
		return err
	}
	if input.Format.ImageVariantID != input.Variant.ID {
		return fmt.Errorf("%w: image format must belong to image variant", ErrInvalid)
	}
	if input.IncusMaterialization != nil {
		if input.Format.Format != ImageFormatQCOW2 {
			return fmt.Errorf("%w: incus materialization requires qcow2 format", ErrInvalid)
		}
		if err := input.IncusMaterialization.Validate(); err != nil {
			return err
		}
		if input.IncusMaterialization.ImageFormatID != input.Format.ID {
			return fmt.Errorf("%w: incus materialization must belong to image format", ErrInvalid)
		}
	}
	if err := validatePublicationAliases(input.Variant.Identity, input.Aliases); err != nil {
		return err
	}
	if input.CompletedAt.IsZero() {
		return fmt.Errorf("%w: completed at is required", ErrInvalid)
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
