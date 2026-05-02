package intake

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
)

var uploadSessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// UploadSessionID identifies imgsrv durable upload-session state.
type UploadSessionID string

// Validate verifies that the upload-session ID is non-empty and path-safe.
func (id UploadSessionID) Validate() error {
	value := string(id)
	if !uploadSessionIDPattern.MatchString(value) {
		return fmt.Errorf("%w: invalid upload session id %q", ErrInvalid, value)
	}

	return nil
}

// UploadSessionState is the durable intake lifecycle state.
type UploadSessionState string

const (
	// UploadSessionUploading means the upload backend may still be receiving bytes.
	UploadSessionUploading UploadSessionState = "uploading"

	// UploadSessionFinishedUnclaimed means the backend reports a complete upload that no job owns yet.
	UploadSessionFinishedUnclaimed UploadSessionState = "finished_unclaimed"

	// UploadSessionClaiming means imgsrv is attempting to move the upload into job-owned working storage.
	UploadSessionClaiming UploadSessionState = "claiming"

	// UploadSessionClaimed means the upload was claimed into a publication job and accepted source artifact.
	UploadSessionClaimed UploadSessionState = "claimed"

	// UploadSessionAbandoned means the upload session should not be claimed.
	UploadSessionAbandoned UploadSessionState = "abandoned"
)

// Validate verifies that the upload-session state is supported.
func (state UploadSessionState) Validate() error {
	switch state {
	case UploadSessionUploading,
		UploadSessionFinishedUnclaimed,
		UploadSessionClaiming,
		UploadSessionClaimed,
		UploadSessionAbandoned:
		return nil
	default:
		return fmt.Errorf("%w: invalid upload session state %q", ErrInvalid, state)
	}
}

// Reconcilable reports whether a non-expired session should be revisited by the reconciler.
func (state UploadSessionState) Reconcilable() bool {
	return state == UploadSessionFinishedUnclaimed || state == UploadSessionClaiming
}

// UploadBackendKind identifies the upload transport/backend that owns mutable upload bytes.
type UploadBackendKind string

const (
	// UploadBackendMultipart identifies the built-in multipart intake adapter.
	UploadBackendMultipart UploadBackendKind = "multipart"

	// UploadBackendTus identifies the future tusd intake adapter.
	UploadBackendTus UploadBackendKind = "tus"

	// UploadMetadataSessionID is the tus metadata key that binds bytes to durable session intent.
	UploadMetadataSessionID = "imgsrv-session-id"

	// UploadMetadataSourceFilename is the tus metadata key for the original source filename.
	UploadMetadataSourceFilename = "source-filename"
)

// Validate verifies that the upload backend kind is supported.
func (kind UploadBackendKind) Validate() error {
	switch kind {
	case UploadBackendMultipart, UploadBackendTus:
		return nil
	default:
		return fmt.Errorf("%w: invalid upload backend kind %q", ErrInvalid, kind)
	}
}

// UploadBackendRef identifies backend-owned mutable upload state.
type UploadBackendRef struct {
	// Kind identifies the upload backend adapter.
	Kind UploadBackendKind

	// ID is the backend-local upload identifier.
	ID string
}

// Validate verifies that the backend reference is complete.
func (ref UploadBackendRef) Validate() error {
	if err := ref.Kind.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(ref.ID) == "" {
		return fmt.Errorf("%w: upload backend ref id is required", ErrInvalid)
	}
	if strings.ContainsRune(ref.ID, '\x00') {
		return fmt.Errorf("%w: upload backend ref id contains NUL", ErrInvalid)
	}

	return nil
}

// PublicationIntent is the publication metadata captured before an upload becomes a job.
type PublicationIntent struct {
	// Identity is the image variant identity being published.
	Identity catalog.VariantIdentity

	// Format is the expected image format for the upload.
	Format catalog.ImageFormat

	// PublishMetadataJSON is the original structured publish metadata.
	PublishMetadataJSON string
}

// Validate verifies that the publication intent can produce a queued publication job.
func (intent PublicationIntent) Validate() error {
	if err := intent.Identity.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := intent.Format.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if strings.TrimSpace(intent.PublishMetadataJSON) == "" {
		return fmt.Errorf("%w: publish metadata json is required", ErrInvalid)
	}

	return nil
}

// UploadSession describes durable intake state owned by imgsrv.
type UploadSession struct {
	// ID identifies the upload session.
	ID UploadSessionID

	// BackendRef identifies the mutable upload backend object.
	BackendRef UploadBackendRef

	// State is the durable upload-session lifecycle state.
	State UploadSessionState

	// Intent is the publication metadata captured for this upload.
	Intent PublicationIntent

	// ExpiresAt is when an incomplete upload can be abandoned.
	ExpiresAt time.Time

	// JobID is set after the session is claimed into a durable job.
	JobID catalog.JobID
}

// Validate verifies that the upload session is internally consistent.
func (session UploadSession) Validate() error {
	if err := session.ID.Validate(); err != nil {
		return err
	}
	if err := session.BackendRef.Validate(); err != nil {
		return err
	}
	if err := session.State.Validate(); err != nil {
		return err
	}
	if err := session.Intent.Validate(); err != nil {
		return err
	}
	if session.ExpiresAt.IsZero() {
		return fmt.Errorf("%w: upload session expires at is required", ErrInvalid)
	}
	if session.State == UploadSessionClaimed {
		if err := session.JobID.Validate(); err != nil {
			return fmt.Errorf("%w: claimed upload session requires job id", ErrInvalid)
		}
	} else if session.JobID != "" {
		return fmt.Errorf("%w: only claimed upload sessions may reference a job", ErrInvalid)
	}

	return nil
}

// CreateUploadSessionInput creates durable upload-session state.
type CreateUploadSessionInput struct {
	// ID identifies the upload session.
	ID UploadSessionID

	// BackendRef identifies the mutable upload backend object.
	BackendRef UploadBackendRef

	// Intent is the publication metadata captured for this upload.
	Intent PublicationIntent

	// ExpiresAt is when the incomplete upload can be abandoned.
	ExpiresAt time.Time

	// CreatedAt is the caller-supplied creation timestamp.
	CreatedAt time.Time
}

// Validate verifies the create-upload-session input.
func (input CreateUploadSessionInput) Validate() error {
	session := UploadSession{
		ID:         input.ID,
		BackendRef: input.BackendRef,
		State:      UploadSessionUploading,
		Intent:     input.Intent,
		ExpiresAt:  input.ExpiresAt,
	}
	if err := session.Validate(); err != nil {
		return err
	}
	if input.CreatedAt.IsZero() {
		return fmt.Errorf("%w: created at is required", ErrInvalid)
	}

	return nil
}

// MarkUploadSessionFinishedInput marks an upload session complete according to its backend.
type MarkUploadSessionFinishedInput struct {
	// ID identifies the upload session.
	ID UploadSessionID

	// FinishedAt is the caller-supplied transition timestamp.
	FinishedAt time.Time
}

// Validate verifies the mark-finished input.
func (input MarkUploadSessionFinishedInput) Validate() error {
	if err := input.ID.Validate(); err != nil {
		return err
	}
	if input.FinishedAt.IsZero() {
		return fmt.Errorf("%w: finished at is required", ErrInvalid)
	}

	return nil
}

// BeginUploadSessionClaimInput marks an upload session as being claimed.
type BeginUploadSessionClaimInput struct {
	// ID identifies the upload session.
	ID UploadSessionID

	// ClaimingAt is the caller-supplied transition timestamp.
	ClaimingAt time.Time
}

// Validate verifies the begin-claim input.
func (input BeginUploadSessionClaimInput) Validate() error {
	if err := input.ID.Validate(); err != nil {
		return err
	}
	if input.ClaimingAt.IsZero() {
		return fmt.Errorf("%w: claiming at is required", ErrInvalid)
	}

	return nil
}

// ClaimUploadSessionWithJobAndSourceInput atomically claims an upload session into a job and source artifact.
type ClaimUploadSessionWithJobAndSourceInput struct {
	// SessionID identifies the upload session to claim.
	SessionID UploadSessionID

	// Job is the queued publication job to create.
	Job catalog.CreatePublicationJobInput

	// Source is the accepted source artifact for the publication job.
	Source catalog.AcceptedSourceArtifact

	// ClaimedAt is the caller-supplied transition timestamp.
	ClaimedAt time.Time
}

// Validate verifies the claim-with-job/source input.
func (input ClaimUploadSessionWithJobAndSourceInput) Validate() error {
	if err := input.SessionID.Validate(); err != nil {
		return err
	}
	if err := (catalog.CreatePublicationJobWithSourceInput{
		Job:    input.Job,
		Source: input.Source,
	}).Validate(); err != nil {
		return err
	}
	if input.ClaimedAt.IsZero() {
		return fmt.Errorf("%w: claimed at is required", ErrInvalid)
	}

	return nil
}

// AbandonUploadSessionInput marks an upload session abandoned.
type AbandonUploadSessionInput struct {
	// ID identifies the upload session.
	ID UploadSessionID

	// AbandonedAt is the caller-supplied transition timestamp.
	AbandonedAt time.Time
}

// Validate verifies the abandon input.
func (input AbandonUploadSessionInput) Validate() error {
	if err := input.ID.Validate(); err != nil {
		return err
	}
	if input.AbandonedAt.IsZero() {
		return fmt.Errorf("%w: abandoned at is required", ErrInvalid)
	}

	return nil
}

// Repository persists durable upload-session state.
type Repository interface {
	CreateUploadSession(context.Context, CreateUploadSessionInput) (UploadSession, error)
	GetUploadSession(context.Context, UploadSessionID) (UploadSession, error)
	MarkUploadSessionFinished(context.Context, MarkUploadSessionFinishedInput) (UploadSession, error)
	BeginUploadSessionClaim(context.Context, BeginUploadSessionClaimInput) (UploadSession, error)
	ClaimUploadSessionWithJobAndSource(
		context.Context,
		ClaimUploadSessionWithJobAndSourceInput,
	) (catalog.PublicationJob, error)
	AbandonUploadSession(context.Context, AbandonUploadSessionInput) (UploadSession, error)
	ListReconcilableUploadSessions(context.Context, time.Time) ([]UploadSession, error)
}
