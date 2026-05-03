package tusupload

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tusdhandler "github.com/tus/tusd/v2/pkg/handler"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
	"github.com/meigma/imgsrv/internal/storage"
)

func TestServiceSerializesReconciliationPasses(t *testing.T) {
	const competingPasses = 4
	repo := newBlockingReconcileRepository(1 + competingPasses)
	service := newReconciliationTestService(t, repo)
	ctx := t.Context()
	errs := make(chan error, 1+competingPasses)

	go func() {
		_, err := service.RunOnce(ctx)
		errs <- err
	}()
	repo.requireEntered(t)

	for range competingPasses {
		go func() {
			_, err := service.RunOnce(ctx)
			errs <- err
		}()
	}

	overlapped := false
	select {
	case <-repo.entered:
		overlapped = true
	case <-time.After(50 * time.Millisecond):
	}
	close(repo.release)

	for range 1 + competingPasses {
		require.NoError(t, <-errs)
	}
	require.False(t, overlapped, "expected competing reconciliation pass to wait")
	assert.Equal(t, int32(1), repo.maxActive.Load())
}

func TestServiceCompletionWakeupsStayAliveUntilShutdown(t *testing.T) {
	repo := &completionWakeupRepository{marked: make(chan intake.UploadSessionID, 1)}
	service := newCompletionWakeupTestService(t, repo)
	commandCtx, cancelCommand := context.WithCancel(context.Background())
	service.Start(context.Background())
	cancelCommand()
	require.ErrorIs(t, commandCtx.Err(), context.Canceled)

	sent := make(chan struct{})
	go func() {
		service.tusd.CompleteUploads <- tusdhandler.HookEvent{
			Upload: tusdhandler.FileInfo{ID: "upl_complete"},
		}
		close(sent)
	}()

	select {
	case <-sent:
	case <-time.After(time.Second):
		require.FailNow(t, "timed out sending completion wakeup")
	}
	select {
	case marked := <-repo.marked:
		assert.Equal(t, intake.UploadSessionID("upl_complete"), marked)
	case <-time.After(time.Second):
		require.FailNow(t, "timed out waiting for completion handling")
	}
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), time.Second)
	defer cancelShutdown()
	require.NoError(t, service.Shutdown(shutdownCtx))
}

func newReconciliationTestService(t *testing.T, repo *blockingReconcileRepository) *Service {
	t.Helper()

	reconciler, err := intake.NewReconciler(intake.ReconcilerOptions{
		Repository: repo,
		Store:      unusedStorageStore{},
		Backends: map[intake.UploadBackendKind]intake.UploadBackend{
			intake.UploadBackendMultipart: unusedBackend{},
			intake.UploadBackendTus:       unusedBackend{},
		},
		NewJobID: func() (catalog.JobID, error) {
			return catalog.JobID("job_unused"), nil
		},
	})
	require.NoError(t, err)

	return &Service{
		reconciler: reconciler,
		now: func() time.Time {
			return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
		},
	}
}

func newCompletionWakeupTestService(t *testing.T, repo *completionWakeupRepository) *Service {
	t.Helper()

	reconciler, err := intake.NewReconciler(intake.ReconcilerOptions{
		Repository: repo,
		Store:      unusedStorageStore{},
		Backends: map[intake.UploadBackendKind]intake.UploadBackend{
			intake.UploadBackendMultipart: unusedBackend{},
			intake.UploadBackendTus:       unusedBackend{},
		},
		NewJobID: func() (catalog.JobID, error) {
			return catalog.JobID("job_unused"), nil
		},
	})
	require.NoError(t, err)

	return &Service{
		repository: repo,
		tusd: &tusdhandler.Handler{
			UnroutedHandler: &tusdhandler.UnroutedHandler{
				CompleteUploads: make(chan tusdhandler.HookEvent),
			},
		},
		reconciler:        reconciler,
		now:               testServiceNow,
		reconcileInterval: time.Hour,
		logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func testServiceNow() time.Time {
	return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
}

type blockingReconcileRepository struct {
	entered   chan struct{}
	release   chan struct{}
	active    atomic.Int32
	maxActive atomic.Int32
}

func newBlockingReconcileRepository(expectedPasses int) *blockingReconcileRepository {
	return &blockingReconcileRepository{
		entered: make(chan struct{}, expectedPasses),
		release: make(chan struct{}),
	}
}

func (repo *blockingReconcileRepository) requireEntered(t *testing.T) {
	t.Helper()

	select {
	case <-repo.entered:
	case <-time.After(time.Second):
		require.FailNow(t, "timed out waiting for reconciliation")
	}
}

func (repo *blockingReconcileRepository) CreateUploadSession(
	context.Context,
	intake.CreateUploadSessionInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *blockingReconcileRepository) GetUploadSession(
	context.Context,
	intake.UploadSessionID,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *blockingReconcileRepository) MarkUploadSessionFinished(
	context.Context,
	intake.MarkUploadSessionFinishedInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *blockingReconcileRepository) BeginUploadSessionClaim(
	context.Context,
	intake.BeginUploadSessionClaimInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *blockingReconcileRepository) ClaimUploadSessionWithJobAndSource(
	context.Context,
	intake.ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	return catalog.PublicationJob{}, errUnexpectedRepositoryCall
}

func (repo *blockingReconcileRepository) AbandonUploadSession(
	context.Context,
	intake.AbandonUploadSessionInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *blockingReconcileRepository) ListReconcilableUploadSessions(
	ctx context.Context,
	_ time.Time,
) ([]intake.UploadSession, error) {
	active := repo.active.Add(1)
	repo.recordMaxActive(active)
	repo.entered <- struct{}{}
	defer repo.active.Add(-1)

	select {
	case <-repo.release:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (repo *blockingReconcileRepository) recordMaxActive(active int32) {
	for {
		maxActive := repo.maxActive.Load()
		if active <= maxActive || repo.maxActive.CompareAndSwap(maxActive, active) {
			return
		}
	}
}

type completionWakeupRepository struct {
	marked chan intake.UploadSessionID
}

func (repo *completionWakeupRepository) CreateUploadSession(
	context.Context,
	intake.CreateUploadSessionInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *completionWakeupRepository) GetUploadSession(
	context.Context,
	intake.UploadSessionID,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *completionWakeupRepository) MarkUploadSessionFinished(
	_ context.Context,
	input intake.MarkUploadSessionFinishedInput,
) (intake.UploadSession, error) {
	repo.marked <- input.ID

	return intake.UploadSession{}, nil
}

func (repo *completionWakeupRepository) BeginUploadSessionClaim(
	context.Context,
	intake.BeginUploadSessionClaimInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *completionWakeupRepository) ClaimUploadSessionWithJobAndSource(
	context.Context,
	intake.ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	return catalog.PublicationJob{}, errUnexpectedRepositoryCall
}

func (repo *completionWakeupRepository) AbandonUploadSession(
	context.Context,
	intake.AbandonUploadSessionInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errUnexpectedRepositoryCall
}

func (repo *completionWakeupRepository) ListReconcilableUploadSessions(
	context.Context,
	time.Time,
) ([]intake.UploadSession, error) {
	return nil, nil
}

type unusedBackend struct{}

func (unusedBackend) CompletedUpload(
	context.Context,
	intake.UploadBackendRef,
) (intake.CompletedUpload, error) {
	return intake.CompletedUpload{}, errUnexpectedRepositoryCall
}

type unusedStorageStore struct{}

func (unusedStorageStore) AcceptUploadedImage(
	context.Context,
	storage.AcceptUploadedImageInput,
) (storage.PendingImage, error) {
	return storage.PendingImage{}, errUnexpectedRepositoryCall
}

func (unusedStorageStore) OpenPendingImage(
	context.Context,
	storage.PendingImageRef,
) (storage.ImageReader, storage.PendingImage, error) {
	return nil, storage.PendingImage{}, errUnexpectedRepositoryCall
}

func (unusedStorageStore) StatPendingImage(
	context.Context,
	storage.PendingImageRef,
) (storage.PendingImage, error) {
	return storage.PendingImage{}, errUnexpectedRepositoryCall
}

func (unusedStorageStore) PublishPendingImage(
	context.Context,
	storage.PublishPendingImageInput,
) (storage.PublishedImage, error) {
	return storage.PublishedImage{}, errUnexpectedRepositoryCall
}

func (unusedStorageStore) OpenPublishedImage(
	context.Context,
	storage.Digest,
) (storage.ImageReader, storage.PublishedImage, error) {
	return nil, storage.PublishedImage{}, errUnexpectedRepositoryCall
}

func (unusedStorageStore) StatPublishedImage(
	context.Context,
	storage.Digest,
) (storage.PublishedImage, error) {
	return storage.PublishedImage{}, errUnexpectedRepositoryCall
}

func (unusedStorageStore) DeletePendingImage(context.Context, storage.PendingImageRef) error {
	return errUnexpectedRepositoryCall
}

func (unusedStorageStore) Close() error {
	return nil
}

var errUnexpectedRepositoryCall = errors.New("unexpected repository call")
