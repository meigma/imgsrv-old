package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
	"github.com/meigma/imgsrv/internal/upload"
)

func TestCreateImageInitializesTusUploadSession(t *testing.T) {
	handler, repo := newUploadHandler(t)
	response := httptest.NewRecorder()
	request := newJSONUploadRequest(validUploadMetadata())

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusAccepted, response.Code)
	assert.Equal(t, "application/json", response.Header().Get("Content-Type"))
	assert.Equal(t, "/api/uploads/upl_http", response.Header().Get("Location"))

	var payload createImageResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	assert.Equal(t, "upl_http", payload.UploadSessionID)
	assert.Equal(t, intake.UploadSessionUploading, payload.State)
	assert.Equal(t, "/api/uploads/tus/", payload.TusCreationURL)
	assert.Equal(t, "imgsrv-session-id dXBsX2h0dHA=", payload.TusUploadMetadata)
	assert.Equal(t, "upl_http", payload.TusMetadata[intake.UploadMetadataSessionID])
	assert.Equal(t, catalog.ImageFormatQCOW2, payload.Format)
	assert.Equal(t, "ubuntu-base", payload.Identity.ReleaseName)
	assert.Equal(t, repo.createInput.ExpiresAt, payload.ExpiresAt)
	assert.Equal(t, intake.UploadBackendTus, repo.createInput.BackendRef.Kind)
	assert.Equal(t, 0, repo.claimCalls)
}

func TestCreateImageRejectsMalformedRequests(t *testing.T) {
	tests := []struct {
		name        string
		body        io.Reader
		contentType string
		wantStatus  int
		wantType    string
	}{
		{
			name:        "unsupported content type",
			body:        bytes.NewBufferString(validUploadMetadata()),
			contentType: "multipart/form-data",
			wantStatus:  http.StatusBadRequest,
			wantType:    invalidUploadProblemType,
		},
		{
			name:        "empty body",
			body:        bytes.NewBufferString(""),
			contentType: "application/json",
			wantStatus:  http.StatusBadRequest,
			wantType:    invalidUploadProblemType,
		},
		{
			name:        "malformed json",
			body:        bytes.NewBufferString(`{"release_name":`),
			contentType: "application/json",
			wantStatus:  http.StatusBadRequest,
			wantType:    invalidUploadProblemType,
		},
		{
			name:        "missing identity",
			body:        bytes.NewBufferString(`{"release_name":""}`),
			contentType: "application/json",
			wantStatus:  http.StatusBadRequest,
			wantType:    invalidUploadProblemType,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, _ := newUploadHandler(t)
			request := httptest.NewRequest(http.MethodPost, "/api/images", test.body)
			request.Header.Set("Content-Type", test.contentType)
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			require.Equal(t, test.wantStatus, response.Code)
			assertProblem(t, response, test.wantType, test.wantStatus, "/api/images")
		})
	}
}

func TestCreateImageMapsUploadFailures(t *testing.T) {
	tests := []struct {
		name       string
		repoErr    error
		wantStatus int
		wantType   string
	}{
		{
			name:       "session conflict",
			repoErr:    intake.ErrConflict,
			wantStatus: http.StatusConflict,
			wantType:   activePublicationProblemType,
		},
		{
			name:       "repository unavailable",
			repoErr:    errors.New("database unavailable"),
			wantStatus: http.StatusInternalServerError,
			wantType:   uploadInternalErrorProblemType,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, repo := newUploadHandler(t)
			repo.createErr = test.repoErr
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, newJSONUploadRequest(validUploadMetadata()))

			require.Equal(t, test.wantStatus, response.Code)
			assertProblem(t, response, test.wantType, test.wantStatus, "/api/images")
		})
	}
}

func TestGetUploadSessionReturnsStatus(t *testing.T) {
	handler, repo := newUploadHandler(t)
	session := testUploadSession("upl_status")
	repo.sessions[session.ID] = session
	request := httptest.NewRequest(http.MethodGet, "/api/uploads/upl_status", nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	var payload uploadSessionResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	assert.Equal(t, "upl_status", payload.UploadSessionID)
	assert.Equal(t, intake.UploadSessionClaimed, payload.State)
	assert.Equal(t, "job_status", payload.JobID)
	assert.Equal(t, "/api/jobs/job_status", payload.JobURL)
}

func newUploadHandler(t *testing.T) (http.Handler, *fakeUploadRepository) {
	t.Helper()

	repo := &fakeUploadRepository{sessions: make(map[intake.UploadSessionID]intake.UploadSession)}
	options := upload.Options{Repository: repo}
	options.NewUploadSessionID = func() (intake.UploadSessionID, error) {
		return "upl_http", nil
	}
	options.Now = fixedHTTPNow
	service, err := upload.NewService(options)
	require.NoError(t, err)

	return NewHandler(HandlerOptions{PublicationUploads: service}), repo
}

type fakeUploadRepository struct {
	mu          sync.Mutex
	createInput intake.CreateUploadSessionInput
	createErr   error
	claimInput  intake.ClaimUploadSessionWithJobAndSourceInput
	claimCalls  int
	sessions    map[intake.UploadSessionID]intake.UploadSession
}

func (repo *fakeUploadRepository) CreateUploadSession(
	_ context.Context,
	input intake.CreateUploadSessionInput,
) (intake.UploadSession, error) {
	repo.mu.Lock()
	defer repo.mu.Unlock()

	repo.createInput = input
	if repo.createErr != nil {
		return intake.UploadSession{}, repo.createErr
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

func (repo *fakeUploadRepository) GetUploadSession(
	_ context.Context,
	id intake.UploadSessionID,
) (intake.UploadSession, error) {
	repo.mu.Lock()
	defer repo.mu.Unlock()

	session, ok := repo.sessions[id]
	if !ok {
		return intake.UploadSession{}, intake.ErrNotFound
	}

	return session, nil
}

func (repo *fakeUploadRepository) MarkUploadSessionFinished(
	_ context.Context,
	input intake.MarkUploadSessionFinishedInput,
) (intake.UploadSession, error) {
	repo.mu.Lock()
	defer repo.mu.Unlock()

	session := repo.sessions[input.ID]
	session.State = intake.UploadSessionFinishedUnclaimed
	repo.sessions[input.ID] = session

	return session, nil
}

func (repo *fakeUploadRepository) BeginUploadSessionClaim(
	_ context.Context,
	input intake.BeginUploadSessionClaimInput,
) (intake.UploadSession, error) {
	repo.mu.Lock()
	defer repo.mu.Unlock()

	session := repo.sessions[input.ID]
	session.State = intake.UploadSessionClaiming
	repo.sessions[input.ID] = session

	return session, nil
}

func (repo *fakeUploadRepository) ClaimUploadSessionWithJobAndSource(
	_ context.Context,
	input intake.ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	repo.mu.Lock()
	defer repo.mu.Unlock()

	repo.claimCalls++
	repo.claimInput = input
	session := repo.sessions[input.SessionID]
	session.State = intake.UploadSessionClaimed
	session.JobID = input.Job.ID
	repo.sessions[input.SessionID] = session

	return catalog.PublicationJob{
		Job: catalog.Job{
			ID:    input.Job.ID,
			Kind:  catalog.JobKindPublication,
			State: catalog.JobQueued,
			Phase: catalog.JobPhaseReceived,
		},
		Sources: []catalog.AcceptedSourceArtifact{input.Source},
	}, nil
}

func (repo *fakeUploadRepository) AbandonUploadSession(
	_ context.Context,
	input intake.AbandonUploadSessionInput,
) (intake.UploadSession, error) {
	repo.mu.Lock()
	defer repo.mu.Unlock()

	session := repo.sessions[input.ID]
	session.State = intake.UploadSessionAbandoned
	repo.sessions[input.ID] = session

	return session, nil
}

func (repo *fakeUploadRepository) ListReconcilableUploadSessions(
	_ context.Context,
	now time.Time,
) ([]intake.UploadSession, error) {
	repo.mu.Lock()
	defer repo.mu.Unlock()

	sessions := make([]intake.UploadSession, 0, len(repo.sessions))
	for _, session := range repo.sessions {
		if session.State.Reconcilable() ||
			session.State == intake.UploadSessionUploading && !session.ExpiresAt.After(now) {
			sessions = append(sessions, session)
		}
	}

	return sessions, nil
}

func newJSONUploadRequest(body string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/api/images", bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")

	return request
}

func assertProblem(
	t *testing.T,
	response *httptest.ResponseRecorder,
	problemType string,
	status int,
	instance string,
) {
	t.Helper()

	assert.Equal(t, problemMediaType, response.Header().Get("Content-Type"))
	var problem Problem
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &problem))
	assert.Equal(t, problemType, problem.Type)
	assert.Equal(t, status, problem.Status)
	assert.Equal(t, instance, problem.Instance)
}

func validUploadMetadata() string {
	return `{"release_name":"ubuntu-base","version":"2026.04.30-1","os":"ubuntu","architecture":"x86_64","variant":"default"}`
}

func testUploadSession(id intake.UploadSessionID) intake.UploadSession {
	return intake.UploadSession{
		ID: id,
		BackendRef: intake.UploadBackendRef{
			Kind: intake.UploadBackendTus,
			ID:   string(id),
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
			PublishMetadataJSON: validUploadMetadata(),
		},
		ExpiresAt: fixedHTTPNow().Add(24 * time.Hour),
		JobID:     "job_status",
	}
}

func fixedHTTPNow() time.Time {
	return time.Date(2026, 5, 1, 21, 0, 0, 0, time.UTC)
}

var _ upload.Repository = (*fakeUploadRepository)(nil)
