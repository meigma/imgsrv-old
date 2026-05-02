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
	sqlitestore "github.com/meigma/imgsrv/internal/store/sqlite"
	"github.com/meigma/imgsrv/internal/tusupload"
	"github.com/meigma/imgsrv/internal/upload"
)

func TestLocalTusUploadFlowCreatesQueuedPublicationJob(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	root := t.TempDir()
	store, err := sqlitestore.Open(ctx, sqlitestore.Config{DataDir: filepath.Join(root, "state")})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	uploadService, err := upload.NewService(upload.Options{
		Repository: store,
		NewUploadSessionID: func() (intake.UploadSessionID, error) {
			return "upl_flow", nil
		},
		Now: fixedHTTPNow,
	})
	require.NoError(t, err)
	tusService, err := tusupload.NewService(tusupload.Options{
		Repository: store,
		UploadDir:  prepareFlowDir(t, filepath.Join(root, "uploads")),
		WorkingDir: prepareFlowDir(t, filepath.Join(root, "working")),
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
		job, getErr := store.GetPublicationJob(ctx, "job_flow")
		if getErr != nil {
			return false
		}

		return job.State == catalog.JobQueued && len(job.Sources) == 1
	}, time.Second, 10*time.Millisecond)

	job, err := store.GetPublicationJob(ctx, "job_flow")
	require.NoError(t, err)
	assert.Equal(t, catalog.JobPhaseReceived, job.Phase)
	require.Len(t, job.Sources, 1)
	assert.Equal(t, "disk.qcow2", job.Sources[0].SourceFilename)
	assert.Equal(t, int64(len("qcow2 data")), job.Sources[0].SizeBytes)
	assert.True(t, filepath.IsAbs(job.Sources[0].Location.Value))
}

func prepareFlowDir(t *testing.T, dir string) string {
	t.Helper()

	require.NoError(t, os.MkdirAll(dir, 0o700))

	return dir
}
