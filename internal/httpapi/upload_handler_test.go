package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
	sqlitestore "github.com/meigma/imgsrv/internal/store/sqlite"
	"github.com/meigma/imgsrv/internal/upload"
)

func TestCreateImageAcceptsMultipartUpload(t *testing.T) {
	handler, repo := newUploadHandler(t, upload.Options{})
	body, contentType := multipartBody(t,
		uploadMetadataPart(t, validUploadMetadata()),
		uploadFilePart(t),
	)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/images", body)
	request.Header.Set("Content-Type", contentType)

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusAccepted, response.Code)
	assert.Equal(t, "application/json", response.Header().Get("Content-Type"))
	assert.Equal(t, "/api/jobs/job_http", response.Header().Get("Location"))

	var payload createImageResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
	assert.Equal(t, "job_http", payload.JobID)
	assert.Equal(t, "/api/jobs/job_http", payload.JobURL)
	assert.Equal(t, catalog.JobQueued, payload.State)
	assert.Equal(t, catalog.JobPhaseReceived, payload.Phase)
	assert.Equal(t, catalog.ImageFormatQCOW2, payload.Format)
	assert.Equal(t, "disk.qcow2", payload.SourceFilename)
	assert.Equal(t, mustHTTPDigest(t, "qcow2 bytes").String(), payload.SourceSHA256)
	assert.Equal(t, int64(len("qcow2 bytes")), payload.SizeBytes)
	assert.Equal(t, "ubuntu-base", payload.Identity.ReleaseName)
	assert.Equal(t, 1, repo.claimCalls)
	assert.NotContains(t, response.Body.String(), "source_location")
	assert.NotContains(t, response.Body.String(), repo.claimInput.Source.Location.Value)
}

func TestCreateImageRejectsMalformedRequests(t *testing.T) {
	tests := []struct {
		name        string
		requestBody func(*testing.T) (io.Reader, string)
		wantStatus  int
		wantType    string
	}{
		{
			name: "unsupported content type",
			requestBody: func(_ *testing.T) (io.Reader, string) {
				return bytes.NewBufferString(`{}`), "application/json"
			},
			wantStatus: http.StatusBadRequest,
			wantType:   invalidUploadProblemType,
		},
		{
			name: "missing metadata",
			requestBody: func(t *testing.T) (io.Reader, string) {
				return multipartBody(t, uploadFilePart(t))
			},
			wantStatus: http.StatusBadRequest,
			wantType:   invalidUploadProblemType,
		},
		{
			name: "missing qcow2",
			requestBody: func(t *testing.T) (io.Reader, string) {
				return multipartBody(t, uploadMetadataPart(t, validUploadMetadata()))
			},
			wantStatus: http.StatusBadRequest,
			wantType:   invalidUploadProblemType,
		},
		{
			name: "malformed json",
			requestBody: func(t *testing.T) (io.Reader, string) {
				return multipartBody(t,
					uploadMetadataPart(t, `{"release_name":`),
					uploadFilePart(t),
				)
			},
			wantStatus: http.StatusBadRequest,
			wantType:   invalidUploadProblemType,
		},
		{
			name: "extra part",
			requestBody: func(t *testing.T) (io.Reader, string) {
				return multipartBody(t,
					uploadMetadataPart(t, validUploadMetadata()),
					uploadFilePart(t),
					uploadFieldPart(t, "extra", "nope"),
				)
			},
			wantStatus: http.StatusBadRequest,
			wantType:   invalidUploadProblemType,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, _ := newUploadHandler(t, upload.Options{})
			body, contentType := test.requestBody(t)
			request := httptest.NewRequest(http.MethodPost, "/api/images", body)
			request.Header.Set("Content-Type", contentType)
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			require.Equal(t, test.wantStatus, response.Code)
			assertProblem(t, response, test.wantType, test.wantStatus)
		})
	}
}

func TestCreateImageMapsUploadFailures(t *testing.T) {
	tests := []struct {
		name       string
		options    upload.Options
		repoErr    error
		wantStatus int
		wantType   string
	}{
		{
			name:       "active publication",
			repoErr:    catalog.ErrActivePublication,
			wantStatus: http.StatusConflict,
			wantType:   activePublicationProblemType,
		},
		{
			name:       "size limit",
			options:    upload.Options{MaxUploadBytes: 4},
			wantStatus: http.StatusRequestEntityTooLarge,
			wantType:   uploadTooLargeProblemType,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, repo := newUploadHandler(t, test.options)
			repo.err = test.repoErr
			body, contentType := multipartBody(t,
				uploadMetadataPart(t, validUploadMetadata()),
				uploadFilePart(t),
			)
			request := httptest.NewRequest(http.MethodPost, "/api/images", body)
			request.Header.Set("Content-Type", contentType)
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			require.Equal(t, test.wantStatus, response.Code)
			assertProblem(t, response, test.wantType, test.wantStatus)
		})
	}
}

func TestCreateImagePersistsJobAndSourceArtifactWithSQLiteStore(t *testing.T) {
	ctx := context.Background()
	store, err := sqlitestore.Open(ctx, sqlitestore.Config{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	service, err := upload.NewService(upload.Options{
		Repository: store,
		UploadDir:  prepareTestDir(t, filepath.Join(t.TempDir(), "uploads")),
		WorkingDir: prepareTestDir(t, filepath.Join(t.TempDir(), "working")),
		NewJobID: func() (catalog.JobID, error) {
			return "job_functional", nil
		},
		NewUploadSessionID: func() (intake.UploadSessionID, error) {
			return "upl_functional", nil
		},
		Now: fixedHTTPNow,
	})
	require.NoError(t, err)
	handler := NewHandler(HandlerOptions{PublicationUploads: service})
	body, contentType := multipartBody(t,
		uploadMetadataPart(t, validUploadMetadata()),
		uploadFilePart(t),
	)
	request := httptest.NewRequest(http.MethodPost, "/api/images", body)
	request.Header.Set("Content-Type", contentType)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusAccepted, response.Code)
	job, err := store.GetPublicationJob(ctx, "job_functional")
	require.NoError(t, err)
	assert.Equal(t, catalog.JobQueued, job.State)
	assert.Equal(t, catalog.JobPhaseReceived, job.Phase)
	assert.Equal(t, catalog.VariantIdentity{
		ReleaseName:  "ubuntu-base",
		Version:      "2026.04.30-1",
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	}, job.Identity)
	require.Len(t, job.Sources, 1)
	assert.Equal(t, catalog.ImageFormatQCOW2, job.Sources[0].Format)
	assert.Equal(t, catalog.SourceLocationLocalPath, job.Sources[0].Location.Kind)
	assert.True(t, filepath.IsAbs(job.Sources[0].Location.Value))
	assert.Equal(t, mustHTTPDigest(t, "qcow2 bytes"), job.Sources[0].SourceSHA256)
	assert.Equal(t, int64(len("qcow2 bytes")), job.Sources[0].SizeBytes)
}

func newUploadHandler(t *testing.T, options upload.Options) (http.Handler, *fakeUploadRepository) {
	t.Helper()

	repo := &fakeUploadRepository{}
	options.Repository = repo
	root := t.TempDir()
	options.UploadDir = prepareTestDir(t, filepath.Join(root, "uploads"))
	options.WorkingDir = prepareTestDir(t, filepath.Join(root, "working"))
	options.NewJobID = func() (catalog.JobID, error) {
		return "job_http", nil
	}
	options.NewUploadSessionID = func() (intake.UploadSessionID, error) {
		return "upl_http", nil
	}
	options.Now = fixedHTTPNow
	service, err := upload.NewService(options)
	require.NoError(t, err)

	return NewHandler(HandlerOptions{PublicationUploads: service}), repo
}

type fakeUploadRepository struct {
	createInput intake.CreateUploadSessionInput
	claimInput  intake.ClaimUploadSessionWithJobAndSourceInput
	err         error
	claimCalls  int
}

func (repo *fakeUploadRepository) CreateUploadSession(
	_ context.Context,
	input intake.CreateUploadSessionInput,
) (intake.UploadSession, error) {
	repo.createInput = input

	return intake.UploadSession{
		ID:         input.ID,
		BackendRef: input.BackendRef,
		State:      intake.UploadSessionUploading,
		Intent:     input.Intent,
		ExpiresAt:  input.ExpiresAt,
	}, nil
}

func (repo *fakeUploadRepository) MarkUploadSessionFinished(
	_ context.Context,
	input intake.MarkUploadSessionFinishedInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{
		ID:         input.ID,
		BackendRef: repo.createInput.BackendRef,
		State:      intake.UploadSessionFinishedUnclaimed,
		Intent:     repo.createInput.Intent,
		ExpiresAt:  repo.createInput.ExpiresAt,
	}, nil
}

func (repo *fakeUploadRepository) BeginUploadSessionClaim(
	_ context.Context,
	input intake.BeginUploadSessionClaimInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{
		ID:         input.ID,
		BackendRef: repo.createInput.BackendRef,
		State:      intake.UploadSessionClaiming,
		Intent:     repo.createInput.Intent,
		ExpiresAt:  repo.createInput.ExpiresAt,
	}, nil
}

func (repo *fakeUploadRepository) ClaimUploadSessionWithJobAndSource(
	_ context.Context,
	input intake.ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	repo.claimCalls++
	repo.claimInput = input
	if repo.err != nil {
		return catalog.PublicationJob{}, repo.err
	}

	return catalog.PublicationJob{
		Job: catalog.Job{
			ID:              input.Job.ID,
			Kind:            catalog.JobKindPublication,
			State:           catalog.JobQueued,
			Phase:           catalog.JobPhaseReceived,
			ProgressPercent: 0,
			ActiveKey:       input.Job.ActiveKey(),
			CreatedAt:       input.Job.CreatedAt,
			UpdatedAt:       input.Job.CreatedAt,
		},
		Identity:            input.Job.Identity,
		Format:              input.Job.Format,
		PublishMetadataJSON: input.Job.PublishMetadataJSON,
		Sources:             []catalog.AcceptedSourceArtifact{input.Source},
	}, nil
}

func (repo *fakeUploadRepository) AbandonUploadSession(
	_ context.Context,
	input intake.AbandonUploadSessionInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{
		ID:         input.ID,
		BackendRef: repo.createInput.BackendRef,
		State:      intake.UploadSessionAbandoned,
		Intent:     repo.createInput.Intent,
		ExpiresAt:  repo.createInput.ExpiresAt,
	}, nil
}

func (repo *fakeUploadRepository) ListReconcilableUploadSessions(
	context.Context,
	time.Time,
) ([]intake.UploadSession, error) {
	return nil, nil
}

func prepareTestDir(t *testing.T, dir string) string {
	t.Helper()

	require.NoError(t, os.MkdirAll(dir, 0o700))

	return dir
}

type uploadMultipartPart func(*testing.T, *multipart.Writer)

func multipartBody(t *testing.T, parts ...uploadMultipartPart) (*bytes.Buffer, string) {
	t.Helper()

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	for _, part := range parts {
		part(t, writer)
	}
	require.NoError(t, writer.Close())

	return body, writer.FormDataContentType()
}

func uploadMetadataPart(t *testing.T, value string) uploadMultipartPart {
	t.Helper()

	return uploadFieldPart(t, "metadata", value)
}

func uploadFieldPart(_ *testing.T, name string, value string) uploadMultipartPart {
	return func(t *testing.T, writer *multipart.Writer) {
		t.Helper()

		part, err := writer.CreateFormField(name)
		require.NoError(t, err)
		_, err = io.WriteString(part, value)
		require.NoError(t, err)
	}
}

func uploadFilePart(_ *testing.T) uploadMultipartPart {
	return func(t *testing.T, writer *multipart.Writer) {
		t.Helper()

		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{
			"name":     "qcow2",
			"filename": "disk.qcow2",
		}))
		header.Set("Content-Type", "application/octet-stream")
		part, err := writer.CreatePart(header)
		require.NoError(t, err)
		_, err = io.WriteString(part, "qcow2 bytes")
		require.NoError(t, err)
	}
}

func assertProblem(t *testing.T, response *httptest.ResponseRecorder, problemType string, status int) {
	t.Helper()

	assert.Equal(t, problemMediaType, response.Header().Get("Content-Type"))
	var problem Problem
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &problem))
	assert.Equal(t, problemType, problem.Type)
	assert.Equal(t, status, problem.Status)
	assert.Equal(t, "/api/images", problem.Instance)
}

func validUploadMetadata() string {
	return `{"release_name":"ubuntu-base","version":"2026.04.30-1","os":"ubuntu","architecture":"x86_64","variant":"default"}`
}

func fixedHTTPNow() time.Time {
	return time.Date(2026, 5, 1, 21, 0, 0, 0, time.UTC)
}

func mustHTTPDigest(t *testing.T, content string) cas.Digest {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	digest, err := cas.ParseSHA256Digest(hex.EncodeToString(sum[:]))
	require.NoError(t, err)

	return digest
}

var _ upload.Repository = (*fakeUploadRepository)(nil)
