package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
	"github.com/meigma/imgsrv/internal/storage"
	"github.com/meigma/imgsrv/internal/tusupload"
	"github.com/meigma/imgsrv/internal/upload"
)

func TestLocalTusUploadFlowCreatesQueuedPublicationJob(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	root := t.TempDir()
	repo := &fakeUploadRepository{sessions: make(map[intake.UploadSessionID]intake.UploadSession)}
	imageStore, err := storage.OpenFilesystemStore(root)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, imageStore.Close())
	})

	uploadService, err := upload.NewService(upload.Options{
		Repository: repo,
		NewUploadSessionID: func() (intake.UploadSessionID, error) {
			return "upl_flow", nil
		},
		Now: fixedHTTPNow,
	})
	require.NoError(t, err)
	tusService, err := tusupload.NewService(tusupload.Options{
		Repository: repo,
		UploadDir:  prepareFlowDir(t, filepath.Join(root, "uploads")),
		Store:      imageStore,
		NewJobID: func() (catalog.JobID, error) {
			return "job_flow", nil
		},
		Now:               fixedHTTPNow,
		ReconcileInterval: time.Hour,
	})
	require.NoError(t, err)
	tusService.Start(ctx)
	handler := NewHandler(HandlerOptions{
		PublicationUploads: uploadService,
		TusUploads:         tusService.Handler(),
		TusUploadPath:      tusupload.BasePath,
	})

	initResponse := httptest.NewRecorder()
	handler.ServeHTTP(initResponse, newJSONUploadRequest(validUploadMetadata()))
	require.Equal(t, http.StatusAccepted, initResponse.Code)
	var initPayload createImageResponse
	require.NoError(t, json.Unmarshal(initResponse.Body.Bytes(), &initPayload))

	createTus := httptest.NewRequest(http.MethodPost, initPayload.TusCreationURL, nil)
	createTus.Header.Set("Tus-Resumable", "1.0.0")
	createTus.Header.Set("Upload-Length", "10")
	createTus.Header.Set(
		"Upload-Metadata",
		initPayload.TusUploadMetadata+",source-filename "+base64.StdEncoding.EncodeToString([]byte("disk.qcow2")),
	)
	tusCreateResponse := httptest.NewRecorder()

	handler.ServeHTTP(tusCreateResponse, createTus)

	require.Equal(t, http.StatusCreated, tusCreateResponse.Code)
	uploadLocation := tusCreateResponse.Header().Get("Location")
	require.NotEmpty(t, uploadLocation)

	patchTus := httptest.NewRequest(http.MethodPatch, uploadLocation, bytes.NewBufferString("qcow2 data"))
	patchTus.Header.Set("Tus-Resumable", "1.0.0")
	patchTus.Header.Set("Upload-Offset", "0")
	patchTus.Header.Set("Content-Type", "application/offset+octet-stream")
	tusPatchResponse := httptest.NewRecorder()

	handler.ServeHTTP(tusPatchResponse, patchTus)

	require.Equal(t, http.StatusNoContent, tusPatchResponse.Code)
	require.Eventually(t, func() bool {
		repo.mu.Lock()
		defer repo.mu.Unlock()

		return repo.claimCalls == 1
	}, time.Second, 10*time.Millisecond)

	repo.mu.Lock()
	claim := repo.claimInput
	repo.mu.Unlock()
	assert.Equal(t, catalog.JobID("job_flow"), claim.Job.ID)
	assert.Equal(t, "disk.qcow2", claim.Source.SourceFilename)
	assert.Equal(t, int64(len("qcow2 data")), claim.Source.SizeBytes)
	assert.Equal(t, catalog.SourceLocationPendingImage, claim.Source.Location.Kind)
	assert.Equal(t, "ingress/jobs/job_flow/source.qcow2", claim.Source.Location.Value)
}

func prepareFlowDir(t *testing.T, dir string) string {
	t.Helper()

	require.NoError(t, os.MkdirAll(dir, 0o700))

	return dir
}
