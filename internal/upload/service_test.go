package upload

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

func TestServiceCreateRecordsTusUploadSessionIntent(t *testing.T) {
	repo := &fakeRepository{}
	service := newTestService(t, repo)
	metadata := validMetadata()

	created, err := service.Create(context.Background(), CreateInput{
		ReleaseName:         "ubuntu-base",
		Version:             "2026.04.30-1",
		OS:                  "ubuntu",
		Architecture:        "x86_64",
		Variant:             "default",
		PublishMetadataJSON: metadata,
	})

	require.NoError(t, err)
	assert.Equal(t, intake.UploadSessionID("upl_test"), created.Session.ID)
	assert.Equal(t, intake.UploadSessionUploading, created.Session.State)
	assert.Equal(t, intake.UploadBackendTus, repo.createInput.BackendRef.Kind)
	assert.Equal(t, "upl_test", repo.createInput.BackendRef.ID)
	assert.Equal(t, testNow().Add(defaultSessionTTL), repo.createInput.ExpiresAt)
	assert.Equal(t, catalog.ImageFormatQCOW2, repo.createInput.Intent.Format)
	assert.Equal(t, metadata, repo.createInput.Intent.PublishMetadataJSON)
	assert.Equal(t, catalog.VariantIdentity{
		ReleaseName:  "ubuntu-base",
		Version:      "2026.04.30-1",
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	}, repo.createInput.Intent.Identity)
}

func TestServiceCreateRejectsInvalidMetadata(t *testing.T) {
	tests := []struct {
		name  string
		input CreateInput
	}{
		{
			name: "malformed json",
			input: CreateInput{
				ReleaseName:         "ubuntu-base",
				Version:             "2026.04.30-1",
				OS:                  "ubuntu",
				Architecture:        "x86_64",
				Variant:             "default",
				PublishMetadataJSON: `{"release_name":`,
			},
		},
		{
			name: "missing identity",
			input: CreateInput{
				ReleaseName:         "",
				Version:             "2026.04.30-1",
				OS:                  "ubuntu",
				Architecture:        "x86_64",
				Variant:             "default",
				PublishMetadataJSON: `{}`,
			},
		},
		{
			name: "unsupported format",
			input: CreateInput{
				ReleaseName:         "ubuntu-base",
				Version:             "2026.04.30-1",
				OS:                  "ubuntu",
				Architecture:        "x86_64",
				Variant:             "default",
				Format:              catalog.ImageFormat("raw"),
				PublishMetadataJSON: `{}`,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := &fakeRepository{}
			service := newTestService(t, repo)

			_, err := service.Create(context.Background(), test.input)

			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidInput)
			assert.Empty(t, repo.createInput.ID)
		})
	}
}

func TestServiceCreateSurfacesRepositoryConflict(t *testing.T) {
	repoErr := intake.ErrConflict
	repo := &fakeRepository{createErr: repoErr}
	service := newTestService(t, repo)

	_, err := service.Create(context.Background(), validCreateInput())

	require.Error(t, err)
	require.ErrorIs(t, err, repoErr)
}

func TestServiceGetReturnsUploadSessionStatus(t *testing.T) {
	repo := &fakeRepository{sessions: make(map[intake.UploadSessionID]intake.UploadSession)}
	service := newTestService(t, repo)
	expected := testUploadSession()
	repo.sessions[expected.ID] = expected

	status, err := service.Get(context.Background(), expected.ID)

	require.NoError(t, err)
	assert.Equal(t, expected, status.Session)
}

func newTestService(t *testing.T, repo Repository) *Service {
	t.Helper()

	options := Options{Repository: repo}
	options.NewUploadSessionID = func() (intake.UploadSessionID, error) {
		return "upl_test", nil
	}
	options.Now = testNow
	service, err := NewService(options)
	require.NoError(t, err)

	return service
}

type fakeRepository struct {
	createInput intake.CreateUploadSessionInput
	createErr   error
	sessions    map[intake.UploadSessionID]intake.UploadSession
}

func (repo *fakeRepository) CreateUploadSession(
	_ context.Context,
	input intake.CreateUploadSessionInput,
) (intake.UploadSession, error) {
	repo.createInput = input
	if repo.createErr != nil {
		return intake.UploadSession{}, repo.createErr
	}
	if repo.sessions == nil {
		repo.sessions = make(map[intake.UploadSessionID]intake.UploadSession)
	}
	session := intake.UploadSession{
		ID:         input.ID,
		BackendRef: input.BackendRef,
		State:      intake.UploadSessionUploading,
		Intent:     input.Intent,
		ExpiresAt:  input.ExpiresAt,
	}
	repo.sessions[session.ID] = session

	return session, nil
}

func (repo *fakeRepository) GetUploadSession(
	_ context.Context,
	id intake.UploadSessionID,
) (intake.UploadSession, error) {
	session, ok := repo.sessions[id]
	if !ok {
		return intake.UploadSession{}, intake.ErrNotFound
	}

	return session, nil
}

func (repo *fakeRepository) MarkUploadSessionFinished(
	context.Context,
	intake.MarkUploadSessionFinishedInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errors.New("unused")
}

func (repo *fakeRepository) BeginUploadSessionClaim(
	context.Context,
	intake.BeginUploadSessionClaimInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errors.New("unused")
}

func (repo *fakeRepository) ClaimUploadSessionWithJobAndSource(
	context.Context,
	intake.ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	return catalog.PublicationJob{}, errors.New("unused")
}

func (repo *fakeRepository) AbandonUploadSession(
	context.Context,
	intake.AbandonUploadSessionInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{}, errors.New("unused")
}

func (repo *fakeRepository) ListReconcilableUploadSessions(
	context.Context,
	time.Time,
) ([]intake.UploadSession, error) {
	return nil, errors.New("unused")
}

func validCreateInput() CreateInput {
	return CreateInput{
		ReleaseName:         "ubuntu-base",
		Version:             "2026.04.30-1",
		OS:                  "ubuntu",
		Architecture:        "x86_64",
		Variant:             "default",
		PublishMetadataJSON: validMetadata(),
	}
}

func validMetadata() string {
	return `{"release_name":"ubuntu-base","version":"2026.04.30-1","os":"ubuntu","architecture":"x86_64","variant":"default","description":"kept raw"}`
}

func testUploadSession() intake.UploadSession {
	return intake.UploadSession{
		ID: "upl_test",
		BackendRef: intake.UploadBackendRef{
			Kind: intake.UploadBackendTus,
			ID:   "upl_test",
		},
		State: intake.UploadSessionClaimed,
		Intent: intake.PublicationIntent{
			Identity: catalog.VariantIdentity{
				ReleaseName:  "ubuntu-base",
				Version:      "2026.04.30-1",
				OS:           "ubuntu",
				Architecture: "x86_64",
				Variant:      "default",
			},
			Format:              catalog.ImageFormatQCOW2,
			PublishMetadataJSON: validMetadata(),
		},
		ExpiresAt: testNow().Add(defaultSessionTTL),
		JobID:     "job_test",
	}
}

func testNow() time.Time {
	return time.Date(2026, 5, 1, 21, 0, 0, 0, time.UTC)
}

var _ Repository = (*fakeRepository)(nil)
