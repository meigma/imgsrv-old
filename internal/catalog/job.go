package catalog

import (
	"fmt"
	"time"
)

// JobState is the durable lifecycle state for a publication job.
type JobState string

const (
	// JobReceived means the upload was accepted and staged.
	JobReceived JobState = "received"

	// JobValidating means validation work is in progress.
	JobValidating JobState = "validating"

	// JobPackaging means digest and packaging work is in progress.
	JobPackaging JobState = "packaging"

	// JobPublishing means catalog publication is in progress.
	JobPublishing JobState = "publishing"

	// JobPublished means publication completed successfully.
	JobPublished JobState = "published"

	// JobFailed means publication failed and will not continue automatically.
	JobFailed JobState = "failed"
)

// Validate verifies that the job state is one of the catalog lifecycle states.
func (state JobState) Validate() error {
	switch state {
	case JobReceived, JobValidating, JobPackaging, JobPublishing, JobPublished, JobFailed:
		return nil
	default:
		return fmt.Errorf("%w: invalid job state %q", ErrInvalid, state)
	}
}

// Incomplete reports whether the state should be considered unfinished during startup recovery.
func (state JobState) Incomplete() bool {
	switch state {
	case JobReceived, JobValidating, JobPackaging, JobPublishing:
		return true
	case JobPublished, JobFailed:
		return false
	default:
		return false
	}
}

// PublicationJob describes durable publication job state.
type PublicationJob struct {
	// ID identifies the publication job.
	ID JobID

	// State is the current durable job lifecycle state.
	State JobState

	// ProgressPercent is caller-facing progress from 0 through 100.
	ProgressPercent int

	// Identity is the image variant identity being published.
	Identity VariantIdentity

	// Format is the directly downloadable image format being published.
	Format ImageFormat

	// StagingPath is the service-owned staging directory or file path for this job.
	StagingPath string

	// PublishMetadataJSON is the original structured publish metadata.
	PublishMetadataJSON string

	// ImageVariantID is set after the job publishes an image variant.
	ImageVariantID ImageVariantID

	// ImageFormatID is set after the job publishes an image format.
	ImageFormatID ImageVariantFormatID

	// FailureMessage explains why a failed job stopped.
	FailureMessage string

	// CreatedAt is when the job was created.
	CreatedAt time.Time

	// UpdatedAt is when the job was last changed.
	UpdatedAt time.Time

	// StartedAt is when processing began, if known.
	StartedAt *time.Time

	// FinishedAt is when processing finished, if known.
	FinishedAt *time.Time

	// Uploads are staged format uploads recorded for the job.
	Uploads []JobUpload
}

// CreatePublicationJobInput creates a durable received publication job.
type CreatePublicationJobInput struct {
	// ID identifies the new job.
	ID JobID

	// Identity is the image variant identity being published.
	Identity VariantIdentity

	// Format is the directly downloadable image format being published.
	Format ImageFormat

	// StagingPath is the service-owned staging path for this job.
	StagingPath string

	// PublishMetadataJSON is the original structured publish metadata.
	PublishMetadataJSON string

	// CreatedAt is the caller-supplied creation timestamp.
	CreatedAt time.Time
}

// Validate verifies the create-job input.
func (input CreatePublicationJobInput) Validate() error {
	if err := input.ID.Validate(); err != nil {
		return err
	}
	if err := input.Identity.Validate(); err != nil {
		return err
	}
	if err := input.Format.Validate(); err != nil {
		return err
	}
	if input.StagingPath == "" {
		return fmt.Errorf("%w: staging path is required", ErrInvalid)
	}
	if input.PublishMetadataJSON == "" {
		return fmt.Errorf("%w: publish metadata json is required", ErrInvalid)
	}
	if input.CreatedAt.IsZero() {
		return fmt.Errorf("%w: created at is required", ErrInvalid)
	}

	return nil
}

// SetPublicationJobStateInput updates caller-facing job progress state.
type SetPublicationJobStateInput struct {
	// ID identifies the job to update.
	ID JobID

	// State is the new job state.
	State JobState

	// ProgressPercent is caller-facing progress from 0 through 100.
	ProgressPercent int

	// UpdatedAt is the caller-supplied update timestamp.
	UpdatedAt time.Time

	// StartedAt sets or replaces the processing start timestamp when non-nil.
	StartedAt *time.Time

	// FinishedAt sets or replaces the processing finish timestamp when non-nil.
	FinishedAt *time.Time
}

// Validate verifies the state-update input.
func (input SetPublicationJobStateInput) Validate() error {
	if err := input.ID.Validate(); err != nil {
		return err
	}
	if err := input.State.Validate(); err != nil {
		return err
	}
	if input.State == JobPublished {
		return fmt.Errorf("%w: published state requires complete publication", ErrInvalid)
	}
	if input.State == JobFailed {
		return fmt.Errorf("%w: failed state requires fail publication job", ErrInvalid)
	}
	if input.ProgressPercent < 0 || input.ProgressPercent > 100 {
		return fmt.Errorf("%w: progress percent must be between 0 and 100", ErrInvalid)
	}
	if input.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: updated at is required", ErrInvalid)
	}

	return nil
}

// FailPublicationJobInput marks a publication job failed.
type FailPublicationJobInput struct {
	// ID identifies the job to fail.
	ID JobID

	// FailureMessage explains the failure.
	FailureMessage string

	// FailedAt is the caller-supplied failure timestamp.
	FailedAt time.Time
}

// Validate verifies the fail-job input.
func (input FailPublicationJobInput) Validate() error {
	if err := input.ID.Validate(); err != nil {
		return err
	}
	if input.FailureMessage == "" {
		return fmt.Errorf("%w: failure message is required", ErrInvalid)
	}
	if input.FailedAt.IsZero() {
		return fmt.Errorf("%w: failed at is required", ErrInvalid)
	}

	return nil
}
