package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArchitectureEndpointsReturnProblemDetailsNotImplemented(t *testing.T) {
	tests := []struct {
		name   string
		method string
		target string
	}{
		{
			name:   "create image",
			method: http.MethodPost,
			target: "/api/images",
		},
		{
			name:   "get image",
			method: http.MethodGet,
			target: "/api/images/image-123",
		},
		{
			name:   "get job",
			method: http.MethodGet,
			target: "/api/jobs/job-123",
		},
		{
			name:   "get simplestreams index",
			method: http.MethodGet,
			target: "/streams/v1/index.json",
		},
		{
			name:   "get simplestreams images",
			method: http.MethodGet,
			target: "/streams/v1/images.json",
		},
	}

	handler := NewHandler(HandlerOptions{})

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.target, nil)
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			require.Equal(t, http.StatusNotImplemented, response.Code)
			assert.Equal(t, problemMediaType, response.Header().Get("Content-Type"))

			var problem Problem
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &problem))
			assert.Equal(t, notImplementedProblemType, problem.Type)
			assert.Equal(t, http.StatusText(http.StatusNotImplemented), problem.Title)
			assert.Equal(t, http.StatusNotImplemented, problem.Status)
			assert.Equal(t, "This endpoint is scaffolded but not implemented yet.", problem.Detail)
			assert.Equal(t, test.target, problem.Instance)
		})
	}
}

func TestStaticCASRouteIsNotRegisteredYet(t *testing.T) {
	handler := NewHandler(HandlerOptions{})
	request := httptest.NewRequest(http.MethodGet, "/cas/sha256/abc123", nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestHandlerLogsRequests(t *testing.T) {
	logs := new(strings.Builder)
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	handler := NewHandler(HandlerOptions{Logger: logger})
	request := httptest.NewRequest(http.MethodGet, "/streams/v1/index.json", nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusNotImplemented, response.Code)
	assert.Contains(t, logs.String(), "level=ERROR")
	assert.Contains(t, logs.String(), `msg="http request"`)
	assert.Contains(t, logs.String(), "method=GET")
	assert.Contains(t, logs.String(), "path=/streams/v1/index.json")
	assert.Contains(t, logs.String(), "status=501")
}
