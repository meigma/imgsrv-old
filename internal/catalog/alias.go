package catalog

import "fmt"

// AliasType describes whether an alias is immutable or mutable.
type AliasType string

const (
	// AliasVersion is a version-specific alias that must not move.
	AliasVersion AliasType = "version"

	// AliasMutable is a convenience alias that may move between release versions.
	AliasMutable AliasType = "mutable"
)

// Validate verifies that the alias type is supported.
func (aliasType AliasType) Validate() error {
	switch aliasType {
	case AliasVersion, AliasMutable:
		return nil
	default:
		return fmt.Errorf("%w: invalid alias type %q", ErrInvalid, aliasType)
	}
}

// Alias describes a current release-version alias target.
type Alias struct {
	// Name is the materialized alias text clients may resolve.
	Name string

	// Type describes whether the alias is immutable or mutable.
	Type AliasType

	// ReleaseID identifies the release that owns this alias.
	ReleaseID ReleaseID

	// ReleaseVersionID identifies the release version this alias targets.
	ReleaseVersionID ReleaseVersionID
}

// AliasAssignment requests an alias target during publication.
type AliasAssignment struct {
	// Name is the release-local alias text to attach to the published release version.
	Name string

	// Type describes whether the alias is immutable or mutable.
	Type AliasType

	// MovementID identifies the alias movement row if the alias is inserted or moved.
	MovementID string
}

// Validate verifies that the alias assignment is complete.
func (assignment AliasAssignment) Validate() error {
	if assignment.Name == "" {
		return fmt.Errorf("%w: alias is required", ErrInvalid)
	}
	if err := assignment.Type.Validate(); err != nil {
		return err
	}
	if assignment.MovementID == "" {
		return fmt.Errorf("%w: alias movement id is required", ErrInvalid)
	}

	return nil
}
