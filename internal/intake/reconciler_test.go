package intake

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/storage"
)

var errUnexpectedStoreCall = errors.New("unexpected storage call")

func TestReconcilerClaimsFinishedSessionsAndAbandonsExpiredUploads(t *testing.T) {
	repo := newFakeRepository(
		testUploadSession(),
		testFinishedSession("upl_finished"),
		testClaimingSession("upl_claiming"),
		testExpiredUploadingSession("upl_expired"),
	)
	backend := &fakeBackend{}
	imageStore := &fakeStorageStore{}
	reconciler, err := NewReconciler(ReconcilerOptions{
		Repository: repo,
		Store:      imageStore,
		Backends: map[UploadBackendKind]UploadBackend{
			UploadBackendMultipart: backend,
			UploadBackendTus:       &fakeBackend{},
		},
		NewJobID: sequentialJobIDs(),
	})
	require.NoError(t, err)

	result, err := reconciler.RunOnce(context.Background(), testTime())

	require.NoError(t, err)
	assert.Equal(t, 2, result.Retried)
	assert.Equal(t, 2, result.Claimed)
	assert.Equal(t, 1, result.Abandoned)
	assert.Equal(t, UploadSessionAbandoned, repo.sessions["upl_expired"].State)
	assert.Equal(t, UploadSessionClaimed, repo.sessions["upl_finished"].State)
	assert.Equal(t, UploadSessionClaimed, repo.sessions["upl_claiming"].State)
	assert.Equal(t, 2, backend.calls)
	assert.Equal(t, 2, imageStore.acceptCalls)
}

func TestReconcilerRetriesAfterBackendOrStorageFailure(t *testing.T) {
	tests := []struct {
		name    string
		backend *fakeBackend
		store   *fakeStorageStore
	}{
		{
			name:    "backend failure",
			backend: &fakeBackend{err: errors.New("backend unavailable")},
			store:   &fakeStorageStore{},
		},
		{
			name:    "storage failure",
			backend: &fakeBackend{},
			store:   &fakeStorageStore{err: errors.New("storage unavailable")},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := newFakeRepository(testFinishedSession("upl_retry"))
			reconciler, err := NewReconciler(ReconcilerOptions{
				Repository: repo,
				Store:      test.store,
				Backends: map[UploadBackendKind]UploadBackend{
					UploadBackendMultipart: test.backend,
					UploadBackendTus:       &fakeBackend{},
				},
				NewJobID: sequentialJobIDs(),
			})
			require.NoError(t, err)

			result, err := reconciler.RunOnce(context.Background(), testTime())

			require.Error(t, err)
			assert.Equal(t, 1, result.Retried)
			assert.Equal(t, 0, result.Claimed)
			assert.Equal(t, UploadSessionClaiming, repo.sessions["upl_retry"].State)
			assert.Empty(t, repo.claims)
		})
	}
}

func TestReconcilerClaimsExpiredCompletedTusUploadBeforeAbandoning(t *testing.T) {
	repo := newFakeRepository(testExpiredTusUploadingSession("upl_tus_expired"))
	backend := &fakeBackend{}
	imageStore := &fakeStorageStore{}
	reconciler, err := NewReconciler(ReconcilerOptions{
		Repository: repo,
		Store:      imageStore,
		Backends: map[UploadBackendKind]UploadBackend{
			UploadBackendMultipart: &fakeBackend{},
			UploadBackendTus:       backend,
		},
		NewJobID: sequentialJobIDs(),
	})
	require.NoError(t, err)

	result, err := reconciler.RunOnce(context.Background(), testTime())

	require.NoError(t, err)
	assert.Equal(t, 1, result.Retried)
	assert.Equal(t, 1, result.Claimed)
	assert.Equal(t, 0, result.Abandoned)
	assert.Equal(t, UploadSessionClaimed, repo.sessions["upl_tus_expired"].State)
	assert.Equal(t, 2, backend.calls)
	assert.Equal(t, 1, imageStore.acceptCalls)
}

func TestReconcilerAbandonsExpiredIncompleteTusUpload(t *testing.T) {
	repo := newFakeRepository(testExpiredTusUploadingSession("upl_tus_incomplete"))
	backend := &fakeBackend{err: ErrUploadIncomplete}
	reconciler, err := NewReconciler(ReconcilerOptions{
		Repository: repo,
		Store:      &fakeStorageStore{},
		Backends: map[UploadBackendKind]UploadBackend{
			UploadBackendMultipart: &fakeBackend{},
			UploadBackendTus:       backend,
		},
		NewJobID: sequentialJobIDs(),
	})
	require.NoError(t, err)

	result, err := reconciler.RunOnce(context.Background(), testTime())

	require.NoError(t, err)
	assert.Equal(t, 0, result.Retried)
	assert.Equal(t, 0, result.Claimed)
	assert.Equal(t, 1, result.Abandoned)
	assert.Equal(t, UploadSessionAbandoned, repo.sessions["upl_tus_incomplete"].State)
	assert.Equal(t, 1, backend.calls)
}

func TestReconcilerCleansBackendAfterClaim(t *testing.T) {
	repo := newFakeRepository(testFinishedSession("upl_cleanup"))
	backend := &fakeBackend{}
	reconciler, err := NewReconciler(ReconcilerOptions{
		Repository: repo,
		Store:      &fakeStorageStore{},
		Backends: map[UploadBackendKind]UploadBackend{
			UploadBackendMultipart: backend,
			UploadBackendTus:       &fakeBackend{},
		},
		NewJobID: sequentialJobIDs(),
	})
	require.NoError(t, err)

	result, err := reconciler.RunOnce(context.Background(), testTime())

	require.NoError(t, err)
	assert.Equal(t, 1, result.Claimed)
	assert.Equal(t, 1, backend.cleanupCalls)
}

func TestReconcilerDeletesPendingImageAndAbandonsOnActivePublicationConflict(t *testing.T) {
	repo := newFakeRepository(testFinishedSession("upl_active_conflict"))
	repo.claimErr = catalog.ErrActivePublication
	backend := &fakeBackend{}
	imageStore := &fakeStorageStore{}
	reconciler, err := NewReconciler(ReconcilerOptions{
		Repository: repo,
		Store:      imageStore,
		Backends: map[UploadBackendKind]UploadBackend{
			UploadBackendMultipart: backend,
			UploadBackendTus:       &fakeBackend{},
		},
		NewJobID: sequentialJobIDs(),
	})
	require.NoError(t, err)

	result, err := reconciler.RunOnce(context.Background(), testTime())

	require.NoError(t, err)
	assert.Equal(t, 0, result.Claimed)
	assert.Equal(t, 1, result.Abandoned)
	assert.Equal(t, UploadSessionAbandoned, repo.sessions["upl_active_conflict"].State)
	assert.Equal(t, 1, imageStore.deleteCalls)
	assert.Equal(t, 1, backend.cleanupCalls)
}

type fakeRepository struct {
	sessions map[UploadSessionID]UploadSession
	claims   []ClaimUploadSessionWithJobAndSourceInput
	claimErr error
}

func newFakeRepository(sessions ...UploadSession) *fakeRepository {
	repo := &fakeRepository{sessions: make(map[UploadSessionID]UploadSession)}
	for _, session := range sessions {
		repo.sessions[session.ID] = session
	}

	return repo
}

func (repo *fakeRepository) CreateUploadSession(
	_ context.Context,
	input CreateUploadSessionInput,
) (UploadSession, error) {
	session := UploadSession{
		ID:         input.ID,
		BackendRef: input.BackendRef,
		State:      UploadSessionUploading,
		Intent:     input.Intent,
		ExpiresAt:  input.ExpiresAt,
	}
	repo.sessions[session.ID] = session

	return session, nil
}

func (repo *fakeRepository) GetUploadSession(_ context.Context, id UploadSessionID) (UploadSession, error) {
	session, ok := repo.sessions[id]
	if !ok {
		return UploadSession{}, ErrNotFound
	}

	return session, nil
}

func (repo *fakeRepository) MarkUploadSessionFinished(
	_ context.Context,
	input MarkUploadSessionFinishedInput,
) (UploadSession, error) {
	session := repo.sessions[input.ID]
	session.State = UploadSessionFinishedUnclaimed
	repo.sessions[input.ID] = session

	return session, nil
}

func (repo *fakeRepository) BeginUploadSessionClaim(
	_ context.Context,
	input BeginUploadSessionClaimInput,
) (UploadSession, error) {
	session := repo.sessions[input.ID]
	session.State = UploadSessionClaiming
	repo.sessions[input.ID] = session

	return session, nil
}

func (repo *fakeRepository) ClaimUploadSessionWithJobAndSource(
	_ context.Context,
	input ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	if repo.claimErr != nil {
		return catalog.PublicationJob{}, repo.claimErr
	}
	session := repo.sessions[input.SessionID]
	session.State = UploadSessionClaimed
	session.JobID = input.Job.ID
	repo.sessions[input.SessionID] = session
	repo.claims = append(repo.claims, input)

	return catalog.PublicationJob{Job: catalog.Job{ID: input.Job.ID}}, nil
}

func (repo *fakeRepository) AbandonUploadSession(
	_ context.Context,
	input AbandonUploadSessionInput,
) (UploadSession, error) {
	session := repo.sessions[input.ID]
	session.State = UploadSessionAbandoned
	repo.sessions[input.ID] = session

	return session, nil
}

func (repo *fakeRepository) ListReconcilableUploadSessions(
	_ context.Context,
	now time.Time,
) ([]UploadSession, error) {
	var sessions []UploadSession
	for _, session := range repo.sessions {
		if session.State.Reconcilable() ||
			(session.State == UploadSessionUploading && session.BackendRef.Kind == UploadBackendTus) ||
			(session.State == UploadSessionUploading && !session.ExpiresAt.After(now)) {
			sessions = append(sessions, session)
		}
	}

	return sessions, nil
}

type fakeBackend struct {
	err          error
	cleanupErr   error
	calls        int
	cleanupCalls int
}

func (backend *fakeBackend) CompletedUpload(_ context.Context, ref UploadBackendRef) (CompletedUpload, error) {
	backend.calls++
	if backend.err != nil {
		return CompletedUpload{}, backend.err
	}

	return CompletedUpload{
		SessionID:      UploadSessionID(ref.ID),
		BackendRef:     ref,
		LocalPath:      LocalUploadPath("/uploads/" + ref.ID + "/disk.qcow2"),
		SourceFilename: "disk.qcow2",
		SizeBytes:      10,
	}, nil
}

func (backend *fakeBackend) CleanupUpload(_ context.Context, _ UploadBackendRef) error {
	backend.cleanupCalls++

	return backend.cleanupErr
}

func sequentialJobIDs() NewJobIDFunc {
	next := 0

	return func() (catalog.JobID, error) {
		next++

		return catalog.JobID("job_reconcile_" + string(rune('0'+next))), nil
	}
}

type fakeStorageStore struct {
	err         error
	acceptCalls int
	deleteCalls int
}

func (store *fakeStorageStore) AcceptUploadedImage(
	_ context.Context,
	input storage.AcceptUploadedImageInput,
) (storage.PendingImage, error) {
	store.acceptCalls++
	if store.err != nil {
		return storage.PendingImage{}, store.err
	}
	if err := input.Uploaded.Validate(); err != nil {
		return storage.PendingImage{}, err
	}
	ref, err := storage.PendingImageRefForJob(input.JobID)
	if err != nil {
		return storage.PendingImage{}, err
	}

	return storage.PendingImage{
		Ref:       ref,
		Digest:    storage.Digest("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"),
		SizeBytes: 10,
		Key:       ref.Key(),
	}, nil
}

func (store *fakeStorageStore) OpenPendingImage(
	context.Context,
	storage.PendingImageRef,
) (storage.ImageReader, storage.PendingImage, error) {
	return nil, storage.PendingImage{}, errUnexpectedStoreCall
}

func (store *fakeStorageStore) StatPendingImage(
	context.Context,
	storage.PendingImageRef,
) (storage.PendingImage, error) {
	return storage.PendingImage{}, errUnexpectedStoreCall
}

func (store *fakeStorageStore) PublishPendingImage(
	context.Context,
	storage.PublishPendingImageInput,
) (storage.PublishedImage, error) {
	return storage.PublishedImage{}, errUnexpectedStoreCall
}

func (store *fakeStorageStore) OpenPublishedImage(
	context.Context,
	storage.Digest,
) (storage.ImageReader, storage.PublishedImage, error) {
	return nil, storage.PublishedImage{}, errUnexpectedStoreCall
}

func (store *fakeStorageStore) StatPublishedImage(
	context.Context,
	storage.Digest,
) (storage.PublishedImage, error) {
	return storage.PublishedImage{}, errUnexpectedStoreCall
}

func (store *fakeStorageStore) DeletePendingImage(context.Context, storage.PendingImageRef) error {
	store.deleteCalls++

	return nil
}

func (store *fakeStorageStore) Close() error {
	return nil
}

func testFinishedSession(id UploadSessionID) UploadSession {
	session := testUploadSession()
	session.ID = id
	session.BackendRef = testBackendRef(id)
	session.State = UploadSessionFinishedUnclaimed

	return session
}

func testExpiredUploadingSession(id UploadSessionID) UploadSession {
	session := testUploadSession()
	session.ID = id
	session.BackendRef = testBackendRef(id)
	session.ExpiresAt = testTime().Add(-time.Minute)

	return session
}

func testExpiredTusUploadingSession(id UploadSessionID) UploadSession {
	session := testExpiredUploadingSession(id)
	session.BackendRef = UploadBackendRef{
		Kind: UploadBackendTus,
		ID:   string(id),
	}

	return session
}
