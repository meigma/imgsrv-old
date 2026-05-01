package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
