package intake

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/storage"
)

// UploadBackend resolves a backend-completed upload from a durable backend reference.
type UploadBackend interface {
	CompletedUpload(context.Context, UploadBackendRef) (CompletedUpload, error)
}

// UploadBackendCleaner removes backend-owned upload state after durable intake resolution.
type UploadBackendCleaner interface {
	CleanupUpload(context.Context, UploadBackendRef) error
}

// NewJobIDFunc returns a job ID for a claimed upload session.
type NewJobIDFunc func() (catalog.JobID, error)

// Reconciler retries durable upload-session transitions after missed backend wakeups.
type Reconciler struct {
	repository Repository
	store      storage.Store
	backends   map[UploadBackendKind]UploadBackend
	newJobID   NewJobIDFunc
}

// ReconcilerOptions configures an upload-session reconciler.
type ReconcilerOptions struct {
	// Repository persists durable upload-session state.
	Repository Repository

	// Store accepts completed upload bytes into shared pending storage.
	Store storage.Store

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
	if options.Store == nil {
		return nil, fmt.Errorf("%w: storage store is required", ErrInvalid)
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
		store:      options.Store,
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

type reconcileSessionResult struct {
	claimed   bool
	abandoned bool
	retried   bool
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
		sessionResult, err := reconciler.reconcileSession(ctx, session, now)
		if sessionResult.retried {
			result.Retried++
		}
		if sessionResult.claimed {
			result.Claimed++
		}
		if sessionResult.abandoned {
			result.Abandoned++
		}
		if err != nil {
			reconcileErr = errors.Join(reconcileErr, err)
		}
	}

	return result, reconcileErr
}

func (reconciler *Reconciler) reconcileSession(
	ctx context.Context,
	session UploadSession,
	now time.Time,
) (reconcileSessionResult, error) {
	switch {
	case session.State == UploadSessionUploading:
		if session.BackendRef.Kind == UploadBackendTus {
			result, err := reconciler.finishAndClaimUploadingSession(ctx, session, now)
			result.retried = result.claimed || result.abandoned || err != nil
			if result.claimed || result.abandoned || err != nil {
				return result, err
			}
		}

		if !session.ExpiresAt.After(now) {
			return reconciler.abandonUploadSession(ctx, session, now)
		}

		return reconcileSessionResult{}, nil
	case session.State.Reconcilable():
		result, err := reconciler.claimFinishedSession(ctx, session, now)
		result.retried = true

		return result, err
	default:
		return reconcileSessionResult{}, nil
	}
}

func (reconciler *Reconciler) abandonUploadSession(
	ctx context.Context,
	session UploadSession,
	now time.Time,
) (reconcileSessionResult, error) {
	if _, err := reconciler.repository.AbandonUploadSession(ctx, AbandonUploadSessionInput{
		ID:          session.ID,
		AbandonedAt: now,
	}); err != nil {
		return reconcileSessionResult{}, err
	}
	if err := reconciler.cleanupUpload(ctx, session.BackendRef); err != nil {
		return reconcileSessionResult{abandoned: true}, err
	}

	return reconcileSessionResult{abandoned: true}, nil
}

func (reconciler *Reconciler) finishAndClaimUploadingSession(
	ctx context.Context,
	session UploadSession,
	now time.Time,
) (reconcileSessionResult, error) {
	backend := reconciler.backends[session.BackendRef.Kind]
	if backend == nil {
		return reconcileSessionResult{}, fmt.Errorf("%w: %q", ErrUnsupportedBackend, session.BackendRef.Kind)
	}

	if _, err := backend.CompletedUpload(ctx, session.BackendRef); err != nil {
		if errors.Is(err, ErrUploadIncomplete) || errors.Is(err, ErrNotFound) {
			return reconcileSessionResult{}, nil
		}

		return reconcileSessionResult{}, err
	}

	finished, err := reconciler.repository.MarkUploadSessionFinished(ctx, MarkUploadSessionFinishedInput{
		ID:         session.ID,
		FinishedAt: now,
	})
	if err != nil {
		return reconcileSessionResult{}, err
	}

	return reconciler.claimFinishedSession(ctx, finished, now)
}

func (reconciler *Reconciler) claimFinishedSession(
	ctx context.Context,
	session UploadSession,
	now time.Time,
) (reconcileSessionResult, error) {
	backend := reconciler.backends[session.BackendRef.Kind]
	if backend == nil {
		return reconcileSessionResult{}, fmt.Errorf("%w: %q", ErrUnsupportedBackend, session.BackendRef.Kind)
	}

	claiming, err := reconciler.repository.BeginUploadSessionClaim(ctx, BeginUploadSessionClaimInput{
		ID:         session.ID,
		ClaimingAt: now,
	})
	if err != nil {
		return reconcileSessionResult{}, err
	}
	completed, err := backend.CompletedUpload(ctx, claiming.BackendRef)
	if err != nil {
		return reconcileSessionResult{}, err
	}
	jobID, err := reconciler.newJobID()
	if err != nil {
		return reconcileSessionResult{}, fmt.Errorf("generate job id: %w", err)
	}
	if validateErr := validateCompletedUploadClaim(claiming, completed, jobID); validateErr != nil {
		return reconcileSessionResult{}, validateErr
	}
	pending, err := reconciler.store.AcceptUploadedImage(ctx, storage.AcceptUploadedImageInput{
		JobID: string(jobID),
		Uploaded: storage.UploadedImage{
			LocalPath: string(completed.LocalPath),
		},
	})
	if err != nil {
		return reconcileSessionResult{}, err
	}
	if pending.SizeBytes != completed.SizeBytes {
		if deleteErr := reconciler.store.DeletePendingImage(ctx, pending.Ref); deleteErr != nil {
			return reconcileSessionResult{}, errors.Join(
				fmt.Errorf("%w: completed upload size does not match accepted pending image", ErrInvalid),
				deleteErr,
			)
		}

		return reconcileSessionResult{}, fmt.Errorf(
			"%w: completed upload size does not match accepted pending image",
			ErrInvalid,
		)
	}

	source := catalog.AcceptedSourceArtifact{
		Format:         claiming.Intent.Format,
		SourceFilename: filepath.Base(filepath.ToSlash(completed.SourceFilename)),
		Location: catalog.SourceLocation{
			Kind:  catalog.SourceLocationPendingImage,
			Value: pending.Ref.Key(),
		},
		SourceSHA256: pending.Digest,
		SizeBytes:    pending.SizeBytes,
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
			Source:    source,
			ClaimedAt: now,
		},
	)
	if err != nil {
		return reconciler.handleClaimFailure(ctx, claiming, pending.Ref, now, err)
	}
	if err := reconciler.cleanupUpload(ctx, claiming.BackendRef); err != nil {
		return reconcileSessionResult{claimed: true}, err
	}

	return reconcileSessionResult{claimed: true}, nil
}

func (reconciler *Reconciler) handleClaimFailure(
	ctx context.Context,
	claiming UploadSession,
	pendingRef storage.PendingImageRef,
	now time.Time,
	err error,
) (reconcileSessionResult, error) {
	if !errors.Is(err, catalog.ErrActivePublication) {
		return reconcileSessionResult{}, err
	}

	if deleteErr := reconciler.store.DeletePendingImage(ctx, pendingRef); deleteErr != nil {
		err = errors.Join(err, fmt.Errorf("delete abandoned pending image: %w", deleteErr))
	}
	if _, abandonErr := reconciler.repository.AbandonUploadSession(ctx, AbandonUploadSessionInput{
		ID:          claiming.ID,
		AbandonedAt: now,
	}); abandonErr != nil {
		return reconcileSessionResult{}, errors.Join(err, abandonErr)
	}
	if cleanupErr := reconciler.cleanupUpload(ctx, claiming.BackendRef); cleanupErr != nil {
		return reconcileSessionResult{abandoned: true}, errors.Join(err, cleanupErr)
	}

	return reconcileSessionResult{abandoned: true}, nil
}

func (reconciler *Reconciler) cleanupUpload(ctx context.Context, ref UploadBackendRef) error {
	backend, ok := reconciler.backends[ref.Kind].(UploadBackendCleaner)
	if !ok {
		return nil
	}
	if err := backend.CleanupUpload(ctx, ref); err != nil {
		return fmt.Errorf("cleanup %s upload %q: %w", ref.Kind, ref.ID, err)
	}

	return nil
}
