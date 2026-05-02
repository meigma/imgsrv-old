package intake

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
)

// UploadBackend resolves a backend-completed upload from a durable backend reference.
type UploadBackend interface {
	CompletedUpload(context.Context, UploadBackendRef) (CompletedUpload, error)
}

// NewJobIDFunc returns a job ID for a claimed upload session.
type NewJobIDFunc func() (catalog.JobID, error)

// Reconciler retries durable upload-session transitions after missed backend wakeups.
type Reconciler struct {
	repository Repository
	claimer    SourceClaimer
	backends   map[UploadBackendKind]UploadBackend
	newJobID   NewJobIDFunc
}

// ReconcilerOptions configures an upload-session reconciler.
type ReconcilerOptions struct {
	// Repository persists durable upload-session state.
	Repository Repository

	// Claimer claims completed uploads into job-owned working storage.
	Claimer SourceClaimer

	// Backends maps upload backend kinds to their adapters.
	Backends map[UploadBackendKind]UploadBackend

	// NewJobID returns a fresh job ID for claimed sessions.
	NewJobID NewJobIDFunc
}

// NewReconciler constructs an upload-session reconciler.
func NewReconciler(options ReconcilerOptions) (*Reconciler, error) {
	if options.Repository == nil {
		return nil, fmt.Errorf("%w: repository is required", ErrInvalid)
	}
	if options.Claimer == nil {
		return nil, fmt.Errorf("%w: source claimer is required", ErrInvalid)
	}
	if options.NewJobID == nil {
		return nil, fmt.Errorf("%w: new job id function is required", ErrInvalid)
	}

	backends := make(map[UploadBackendKind]UploadBackend, len(options.Backends))
	for kind, backend := range options.Backends {
		if err := kind.Validate(); err != nil {
			return nil, err
		}
		if backend == nil {
			return nil, fmt.Errorf("%w: backend %q is nil", ErrInvalid, kind)
		}
		backends[kind] = backend
	}

	return &Reconciler{
		repository: options.Repository,
		claimer:    options.Claimer,
		backends:   backends,
		newJobID:   options.NewJobID,
	}, nil
}

// ReconcileResult summarizes one reconciler pass.
type ReconcileResult struct {
	// Claimed is the number of sessions claimed into jobs.
	Claimed int

	// Abandoned is the number of expired incomplete sessions abandoned.
	Abandoned int

	// Retried is the number of finished sessions attempted.
	Retried int
}

// RunOnce reconciles sessions that need recovery work at the supplied time.
func (reconciler *Reconciler) RunOnce(ctx context.Context, now time.Time) (ReconcileResult, error) {
	if now.IsZero() {
		return ReconcileResult{}, fmt.Errorf("%w: now is required", ErrInvalid)
	}

	sessions, err := reconciler.repository.ListReconcilableUploadSessions(ctx, now)
	if err != nil {
		return ReconcileResult{}, err
	}

	var result ReconcileResult
	var reconcileErr error
	for _, session := range sessions {
		switch {
		case session.State == UploadSessionUploading && !session.ExpiresAt.After(now):
			if _, err := reconciler.repository.AbandonUploadSession(ctx, AbandonUploadSessionInput{
				ID:          session.ID,
				AbandonedAt: now,
			}); err != nil {
				reconcileErr = errors.Join(reconcileErr, err)
				continue
			}
			result.Abandoned++
		case session.State.Reconcilable():
			result.Retried++
			if err := reconciler.claimFinishedSession(ctx, session, now); err != nil {
				reconcileErr = errors.Join(reconcileErr, err)
				continue
			}
			result.Claimed++
		}
	}

	return result, reconcileErr
}

func (reconciler *Reconciler) claimFinishedSession(
	ctx context.Context,
	session UploadSession,
	now time.Time,
) error {
	backend := reconciler.backends[session.BackendRef.Kind]
	if backend == nil {
		return fmt.Errorf("%w: %q", ErrUnsupportedBackend, session.BackendRef.Kind)
	}

	claiming, err := reconciler.repository.BeginUploadSessionClaim(ctx, BeginUploadSessionClaimInput{
		ID:         session.ID,
		ClaimingAt: now,
	})
	if err != nil {
		return err
	}
	completed, err := backend.CompletedUpload(ctx, claiming.BackendRef)
	if err != nil {
		return err
	}
	jobID, err := reconciler.newJobID()
	if err != nil {
		return fmt.Errorf("generate job id: %w", err)
	}
	working, err := reconciler.claimer.Claim(ctx, ClaimSourceInput{
		Session:   claiming,
		Completed: completed,
		JobID:     jobID,
	})
	if err != nil {
		return err
	}
	jobInput := catalog.CreatePublicationJobInput{
		ID:                  jobID,
		Identity:            claiming.Intent.Identity,
		Format:              claiming.Intent.Format,
		PublishMetadataJSON: claiming.Intent.PublishMetadataJSON,
		CreatedAt:           now,
	}
	_, err = reconciler.repository.ClaimUploadSessionWithJobAndSource(
		ctx,
		ClaimUploadSessionWithJobAndSourceInput{
			SessionID: claiming.ID,
			Job:       jobInput,
			Source:    working.AcceptedSourceArtifact(),
			ClaimedAt: now,
		},
	)
	if err != nil {
		return err
	}

	return nil
}
