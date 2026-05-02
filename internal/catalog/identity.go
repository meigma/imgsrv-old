package catalog

import (
	"fmt"
	"strings"
)

// ReleaseID identifies a durable release line.
type ReleaseID string

// ReleaseVersionID identifies an immutable logical release version.
type ReleaseVersionID string

// ImageVariantID identifies a concrete published image variant.
type ImageVariantID string

// ImageVariantFormatID identifies one stored format for an image variant.
type ImageVariantFormatID string

// IncusMaterializationID identifies an Incus projection for a stored image format.
type IncusMaterializationID string

// JobID identifies a publication job.
type JobID string

// Release describes a long-lived image line.
type Release struct {
	// ID identifies the release line.
	ID ReleaseID

	// Name is the publisher-facing release name.
	Name string

	// Title is an optional display title for the release line.
	Title string

	// Description is an optional description for the release line.
	Description string
}

// ReleaseVersion describes an immutable logical release version.
type ReleaseVersion struct {
	// ID identifies the release version.
	ID ReleaseVersionID

	// ReleaseID identifies the owning release line.
	ReleaseID ReleaseID

	// Version is the publisher-facing version string.
	Version string
}

// VariantIdentity uniquely identifies one concrete release version variant.
type VariantIdentity struct {
	// ReleaseName is the publisher-facing release name.
	ReleaseName string

	// Version is the publisher-facing release version.
	Version string

	// OS is the publisher-facing operating system dimension.
	OS string

	// Architecture is the publisher-facing architecture value.
	Architecture string

	// Variant is the publisher-facing image variant.
	Variant string
}

// Validate verifies that the release contains its durable identity fields.
func (release Release) Validate() error {
	if err := release.ID.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(release.Name) == "" {
		return fmt.Errorf("%w: release name is required", ErrInvalid)
	}

	return nil
}

// Validate verifies that the release version contains its durable identity fields.
func (version ReleaseVersion) Validate() error {
	if err := version.ID.Validate(); err != nil {
		return err
	}
	if err := version.ReleaseID.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(version.Version) == "" {
		return fmt.Errorf("%w: version is required", ErrInvalid)
	}

	return nil
}

// Validate verifies that the identity contains every immutable variant identity field.
func (identity VariantIdentity) Validate() error {
	if strings.TrimSpace(identity.ReleaseName) == "" {
		return fmt.Errorf("%w: release name is required", ErrInvalid)
	}
	if strings.TrimSpace(identity.Version) == "" {
		return fmt.Errorf("%w: version is required", ErrInvalid)
	}
	if strings.TrimSpace(identity.OS) == "" {
		return fmt.Errorf("%w: os is required", ErrInvalid)
	}
	if strings.TrimSpace(identity.Architecture) == "" {
		return fmt.Errorf("%w: architecture is required", ErrInvalid)
	}
	if strings.TrimSpace(identity.Variant) == "" {
		return fmt.Errorf("%w: variant is required", ErrInvalid)
	}

	return nil
}

// VersionAlias returns the required immutable release-version alias for this identity.
func (identity VariantIdentity) VersionAlias() string {
	return identity.Version
}

// Validate verifies that the release ID is present.
func (id ReleaseID) Validate() error {
	if strings.TrimSpace(string(id)) == "" {
		return fmt.Errorf("%w: release id is required", ErrInvalid)
	}

	return nil
}

// Validate verifies that the release version ID is present.
func (id ReleaseVersionID) Validate() error {
	if strings.TrimSpace(string(id)) == "" {
		return fmt.Errorf("%w: release version id is required", ErrInvalid)
	}

	return nil
}

// Validate verifies that the image variant ID is present.
func (id ImageVariantID) Validate() error {
	if strings.TrimSpace(string(id)) == "" {
		return fmt.Errorf("%w: image variant id is required", ErrInvalid)
	}

	return nil
}

// Validate verifies that the image variant format ID is present.
func (id ImageVariantFormatID) Validate() error {
	if strings.TrimSpace(string(id)) == "" {
		return fmt.Errorf("%w: image variant format id is required", ErrInvalid)
	}

	return nil
}

// Validate verifies that the Incus materialization ID is present.
func (id IncusMaterializationID) Validate() error {
	if strings.TrimSpace(string(id)) == "" {
		return fmt.Errorf("%w: incus materialization id is required", ErrInvalid)
	}

	return nil
}

// Validate verifies that the job ID is present.
func (id JobID) Validate() error {
	if strings.TrimSpace(string(id)) == "" {
		return fmt.Errorf("%w: job id is required", ErrInvalid)
	}

	return nil
}
