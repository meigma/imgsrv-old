//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

const (
	jsonMediaType          = "application/json"
	tusVersion             = "1.0.0"
	tusPatchContentType    = "application/offset+octet-stream"
	uploadPollTimeout      = 5 * time.Second
	uploadPollInterval     = 100 * time.Millisecond
	uploadSessionMetadata  = intake.UploadMetadataSessionID
	uploadFilenameMetadata = intake.UploadMetadataSourceFilename
)

type client struct {
	BaseURL string
	HTTP    *http.Client
}

type createImageRequest struct {
	ReleaseName  string              `json:"release_name"`
	Version      string              `json:"version"`
	OS           string              `json:"os"`
	Architecture string              `json:"architecture"`
	Variant      string              `json:"variant"`
	Format       catalog.ImageFormat `json:"format,omitempty"`
}

type createImageResponse struct {
	UploadSessionID   string                    `json:"upload_session_id"`
	State             intake.UploadSessionState `json:"state"`
	ExpiresAt         time.Time                 `json:"expires_at"`
	Location          string                    `json:"-"`
	TusCreationURL    string                    `json:"tus_creation_url"`
	TusUploadMetadata string                    `json:"tus_upload_metadata"`
	TusMetadata       map[string]string         `json:"tus_metadata"`
	Identity          imageIdentity             `json:"identity"`
	Format            catalog.ImageFormat       `json:"format"`
}

type imageIdentity struct {
	ReleaseName  string `json:"release_name"`
	Version      string `json:"version"`
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

type uploadSessionResponse struct {
	UploadSessionID string                    `json:"upload_session_id"`
	State           intake.UploadSessionState `json:"state"`
	ExpiresAt       time.Time                 `json:"expires_at"`
	JobID           string                    `json:"job_id,omitempty"`
	JobURL          string                    `json:"job_url,omitempty"`
}

func (client client) createImage(t *testing.T, input createImageRequest) createImageResponse {
	t.Helper()

	body, err := json.Marshal(input)
	require.NoError(t, err)

	request, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodPost,
		client.absoluteURL("/api/images"),
		bytes.NewReader(body),
	)
	require.NoError(t, err)
	request.Header.Set("Content-Type", jsonMediaType)

	response := client.do(t, request)
	defer response.Body.Close()

	require.Equal(t, http.StatusAccepted, response.StatusCode)
	assert.Equal(t, jsonMediaType, response.Header.Get("Content-Type"))
	assert.NotEmpty(t, response.Header.Get("Location"))

	var payload createImageResponse
	require.NoError(t, json.NewDecoder(response.Body).Decode(&payload))
	payload.Location = response.Header.Get("Location")

	return payload
}

func (client client) createTusUpload(
	t *testing.T,
	created createImageResponse,
	sourceFilename string,
	sizeBytes int,
) string {
	t.Helper()

	request, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodPost,
		client.absoluteURL(created.TusCreationURL),
		nil,
	)
	require.NoError(t, err)
	request.Header.Set("Tus-Resumable", tusVersion)
	request.Header.Set("Upload-Length", fmt.Sprintf("%d", sizeBytes))
	request.Header.Set("Upload-Metadata", metadataWithSourceFilename(created.TusUploadMetadata, sourceFilename))

	response := client.do(t, request)
	defer response.Body.Close()

	require.Equal(t, http.StatusCreated, response.StatusCode)
	location := response.Header.Get("Location")
	require.NotEmpty(t, location)

	return client.absoluteURL(location)
}

func (client client) patchTusUpload(t *testing.T, uploadURL string, content []byte) {
	t.Helper()

	request, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodPatch,
		uploadURL,
		bytes.NewReader(content),
	)
	require.NoError(t, err)
	request.Header.Set("Tus-Resumable", tusVersion)
	request.Header.Set("Upload-Offset", "0")
	request.Header.Set("Content-Type", tusPatchContentType)

	response := client.do(t, request)
	defer response.Body.Close()

	require.Equal(t, http.StatusNoContent, response.StatusCode)
}

func (client client) getUploadSession(t *testing.T, uploadSessionID string) uploadSessionResponse {
	t.Helper()

	request, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		client.absoluteURL("/api/uploads/"+url.PathEscape(uploadSessionID)),
		nil,
	)
	require.NoError(t, err)

	response := client.do(t, request)
	defer response.Body.Close()

	require.Equal(t, http.StatusOK, response.StatusCode)
	var payload uploadSessionResponse
	require.NoError(t, json.NewDecoder(response.Body).Decode(&payload))

	return payload
}

func (client client) waitForClaimedUpload(t *testing.T, uploadSessionID string) uploadSessionResponse {
	t.Helper()

	var status uploadSessionResponse
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		status = client.getUploadSession(t, uploadSessionID)
		assert.Equal(collect, intake.UploadSessionClaimed, status.State)
		assert.NotEmpty(collect, status.JobID)
		assert.NotEmpty(collect, status.JobURL)
	}, uploadPollTimeout, uploadPollInterval)

	return status
}

func (client client) do(t *testing.T, request *http.Request) *http.Response {
	t.Helper()

	response, err := client.HTTP.Do(request)
	require.NoError(t, err)

	return response
}

func (client client) absoluteURL(pathOrURL string) string {
	if strings.HasPrefix(pathOrURL, "http://") || strings.HasPrefix(pathOrURL, "https://") {
		return pathOrURL
	}

	return client.BaseURL + pathOrURL
}

func metadataWithSourceFilename(existing string, sourceFilename string) string {
	sourceMetadata := uploadFilenameMetadata + " " + base64.StdEncoding.EncodeToString([]byte(sourceFilename))
	if strings.TrimSpace(existing) == "" {
		return sourceMetadata
	}

	return existing + "," + sourceMetadata
}
