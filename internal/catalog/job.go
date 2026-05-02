package catalog

import (
	"fmt"
	"time"
)

// JobKind identifies the workflow a durable job belongs to.
type JobKind string

const (
	// JobKindPublication identifies a job that publishes an image format.
	JobKindPublication JobKind = "publication"
)

// Validate verifies that the job kind is supported by the current catalog.
func (kind JobKind) Validate() error {
	switch kind {
	case JobKindPublication:
		return nil
	default:
		return fmt.Errorf("%w: invalid job kind %q", ErrInvalid, kind)
	}
}

// JobState is the generic durable lifecycle state for a job.
type JobState string

const (
	// JobQueued means the job has been accepted but processing has not started.
	JobQueued JobState = "queued"

	// JobRunning means the job is actively being processed.
	JobRunning JobState = "running"

	// JobSucceeded means the job completed successfully.
	JobSucceeded JobState = "succeeded"

	// JobFailed means the job failed and will not continue automatically.
	JobFailed JobState = "failed"
)

// Validate verifies that the job state is one of the generic lifecycle states.
func (state JobState) Validate() error {
	switch state {
	case JobQueued, JobRunning, JobSucceeded, JobFailed:
		return nil
	default:
		return fmt.Errorf("%w: invalid job state %q", ErrInvalid, state)
	}
}

// Incomplete reports whether the state should be considered unfinished during startup recovery.
func (state JobState) Incomplete() bool {
	switch state {
	case JobQueued, JobRunning:
		return true
	case JobSucceeded, JobFailed:
		return false
	default:
		return false
	}
}

// JobPhase is caller-facing workflow progress detail.
type JobPhase string

const (
	// JobPhaseReceived means a publication upload was accepted and staged.
	JobPhaseReceived JobPhase = "received"

	// JobPhaseValidating means publication validation work is in progress.
	JobPhaseValidating JobPhase = "validating"

	// JobPhasePackaging means publication digest and packaging work is in progress.
	JobPhasePackaging JobPhase = "packaging"

	// JobPhasePublishing means catalog publication is in progress.
	JobPhasePublishing JobPhase = "publishing"

	// JobPhasePublished means publication completed successfully.
	JobPhasePublished JobPhase = "published"
)

// Validate verifies that the job phase is supported by the current catalog.
func (phase JobPhase) Validate() error {
	switch phase {
	case JobPhaseReceived, JobPhaseValidating, JobPhasePackaging, JobPhasePublishing, JobPhasePublished:
		return nil
	default:
		return fmt.Errorf("%w: invalid job phase %q", ErrInvalid, phase)
	}
}

// Job describes generic durable job execution state.
type Job struct {
	// ID identifies the job.
	ID JobID

	// Kind identifies the workflow that owns the job.
	Kind JobKind

	// State is the generic durable job lifecycle state.
	State JobState

	// Phase is workflow-specific caller-facing progress detail.
	Phase JobPhase

	// ProgressPercent is caller-facing progress from 0 through 100.
	ProgressPercent int

	// ActiveKey is the workflow-specific key used to prevent duplicate active work.
	ActiveKey string

	// StagingPath is the service-owned staging directory or file path for this job.
	StagingPath string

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
}

// PublicationJob describes durable publication workflow state.
type PublicationJob struct {
	// Job is the generic durable execution state.
	Job

	// Identity is the image variant identity being published.
	Identity VariantIdentity

	// Format is the directly downloadable image format being published.
	Format ImageFormat

	// PublishMetadataJSON is the original structured publish metadata.
	PublishMetadataJSON string

	// ImageVariantID is set after the job publishes an image variant.
	ImageVariantID ImageVariantID

	// ImageFormatID is set after the job publishes an image format.
	ImageFormatID ImageVariantFormatID

	// Uploads are staged format uploads recorded for the publication job.
	Uploads []PublicationJobUpload
}

// CreatePublicationJobInput creates a durable queued publication job.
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

// CreatePublicationJobWithUploadInput creates a queued publication job and its accepted upload atomically.
type CreatePublicationJobWithUploadInput struct {
	// Job is the queued publication job to create.
	Job CreatePublicationJobInput

	// Upload is the staged upload accepted for the publication job.
	Upload PublicationJobUpload
}

// Validate verifies the create-publication-job input.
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

// Validate verifies the atomic create-publication-job-with-upload input.
func (input CreatePublicationJobWithUploadInput) Validate() error {
	if err := input.Job.Validate(); err != nil {
		return err
	}
	if err := input.Upload.Validate(); err != nil {
		return err
	}
	if input.Upload.Format != input.Job.Format {
		return fmt.Errorf("%w: upload format must match publication job format", ErrInvalid)
	}

	return nil
}

// ActiveKey returns the generic active-work key for the publication job.
func (input CreatePublicationJobInput) ActiveKey() string {
	return PublicationActiveKey(input.Identity, input.Format)
}

// SetJobStateInput updates caller-facing job progress state.
type SetJobStateInput struct {
	// ID identifies the job to update.
	ID JobID

	// State is the new generic job state.
	State JobState

	// Phase is the workflow-specific progress phase.
	Phase JobPhase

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
func (input SetJobStateInput) Validate() error {
	if err := input.ID.Validate(); err != nil {
		return err
	}
	if err := input.State.Validate(); err != nil {
		return err
	}
	if input.State == JobSucceeded {
		return fmt.Errorf("%w: succeeded state requires workflow completion", ErrInvalid)
	}
	if input.State == JobFailed {
		return fmt.Errorf("%w: failed state requires fail job", ErrInvalid)
	}
	if err := input.Phase.Validate(); err != nil {
		return err
	}
	if input.ProgressPercent < 0 || input.ProgressPercent > 100 {
		return fmt.Errorf("%w: progress percent must be between 0 and 100", ErrInvalid)
	}
	if input.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: updated at is required", ErrInvalid)
	}

	return nil
}

// FailJobInput marks a job failed.
type FailJobInput struct {
	// ID identifies the job to fail.
	ID JobID

	// FailureMessage explains the failure.
	FailureMessage string

	// FailedAt is the caller-supplied failure timestamp.
	FailedAt time.Time
}

// Validate verifies the fail-job input.
func (input FailJobInput) Validate() error {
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

// PublicationActiveKey returns the active-work key for one publication identity.
func PublicationActiveKey(identity VariantIdentity, format ImageFormat) string {
	return fmt.Sprintf(
		"release_name=%d:%s|version=%d:%s|os=%d:%s|architecture=%d:%s|variant=%d:%s|format=%d:%s",
		len(identity.ReleaseName),
		identity.ReleaseName,
		len(identity.Version),
		identity.Version,
		len(identity.OS),
		identity.OS,
		len(identity.Architecture),
		identity.Architecture,
		len(identity.Variant),
		identity.Variant,
		len(format),
		format,
	)
}
