package catalog

import (
	"fmt"
	"strings"
)

// ImageID identifies a durable image version.
type ImageID string

// JobID identifies a publication job.
type JobID string

// Identity uniquely identifies an immutable image version.
type Identity struct {
	// Name is the publisher-facing image name.
	Name string

	// Version is the publisher-facing image version.
	Version string

	// Architecture is the publisher-facing architecture value.
	Architecture string

	// Variant is the publisher-facing image variant.
	Variant string
}

// Validate verifies that the identity contains every immutable identity field.
func (identity Identity) Validate() error {
	if strings.TrimSpace(identity.Name) == "" {
		return fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if strings.TrimSpace(identity.Version) == "" {
		return fmt.Errorf("%w: version is required", ErrInvalid)
	}
	if strings.TrimSpace(identity.Architecture) == "" {
		return fmt.Errorf("%w: architecture is required", ErrInvalid)
	}
	if strings.TrimSpace(identity.Variant) == "" {
		return fmt.Errorf("%w: variant is required", ErrInvalid)
	}

	return nil
}

// VersionAlias returns the required immutable alias for this identity.
func (identity Identity) VersionAlias() string {
	return identity.Name + "/" + identity.Version
}

// Validate verifies that the image ID is present.
func (id ImageID) Validate() error {
	if strings.TrimSpace(string(id)) == "" {
		return fmt.Errorf("%w: image id is required", ErrInvalid)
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
