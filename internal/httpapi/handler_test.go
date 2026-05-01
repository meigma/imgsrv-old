package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/cas"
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

func TestStaticCASRouteIsNotRegisteredByDefault(t *testing.T) {
	handler := NewHandler(HandlerOptions{})
	request := httptest.NewRequest(http.MethodGet, "/cas/sha256/abc123", nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestStaticCASRouteCanBeDisabled(t *testing.T) {
	store := openTestCASStore(t)
	digest := putTestCASBlob(t, store)
	handler := NewHandler(HandlerOptions{
		CASStore: store,
	})
	request := httptest.NewRequest(http.MethodGet, casTarget(digest), nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestStaticCASRouteServesBlob(t *testing.T) {
	store := openTestCASStore(t)
	digest := putTestCASBlob(t, store)
	handler := NewHandler(HandlerOptions{
		ServeCAS: true,
		CASStore: store,
	})
	request := httptest.NewRequest(http.MethodGet, casTarget(digest), nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, "hello world", response.Body.String())
	assert.Equal(t, immutableCacheControl, response.Header().Get("Cache-Control"))
	assert.Equal(t, octetStreamMediaType, response.Header().Get("Content-Type"))
	assert.Equal(t, "11", response.Header().Get("Content-Length"))
}

func TestStaticCASRouteSupportsHead(t *testing.T) {
	store := openTestCASStore(t)
	digest := putTestCASBlob(t, store)
	handler := NewHandler(HandlerOptions{
		ServeCAS: true,
		CASStore: store,
	})
	request := httptest.NewRequest(http.MethodHead, casTarget(digest), nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	assert.Empty(t, response.Body.String())
	assert.Equal(t, immutableCacheControl, response.Header().Get("Cache-Control"))
	assert.Equal(t, octetStreamMediaType, response.Header().Get("Content-Type"))
	assert.Equal(t, "11", response.Header().Get("Content-Length"))
}

func TestStaticCASRouteSupportsRangeRequests(t *testing.T) {
	store := openTestCASStore(t)
	digest := putTestCASBlob(t, store)
	handler := NewHandler(HandlerOptions{
		ServeCAS: true,
		CASStore: store,
	})
	request := httptest.NewRequest(http.MethodGet, casTarget(digest), nil)
	request.Header.Set("Range", "bytes=0-4")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusPartialContent, response.Code)
	assert.Equal(t, "hello", response.Body.String())
	assert.Equal(t, "bytes 0-4/11", response.Header().Get("Content-Range"))
	assert.Equal(t, "5", response.Header().Get("Content-Length"))
	assert.Equal(t, immutableCacheControl, response.Header().Get("Cache-Control"))
	assert.Equal(t, octetStreamMediaType, response.Header().Get("Content-Type"))
}

func TestStaticCASRouteRejectsInvalidPaths(t *testing.T) {
	store := openTestCASStore(t)
	digest := digestForContent(t, "missing blob")
	uppercaseDigest := strings.ToUpper(digest.String())
	handler := NewHandler(HandlerOptions{
		ServeCAS: true,
		CASStore: store,
	})

	tests := []struct {
		name   string
		target string
	}{
		{
			name:   "unsharded digest",
			target: "/cas/sha256/" + digest.String(),
		},
		{
			name:   "prefix mismatch",
			target: "/cas/sha256/ff/" + digest.String(),
		},
		{
			name:   "bad digest",
			target: "/cas/sha256/aa/not-a-digest",
		},
		{
			name:   "uppercase digest",
			target: "/cas/sha256/" + uppercaseDigest[:2] + "/" + uppercaseDigest,
		},
		{
			name:   "extra path component",
			target: casTarget(digest) + "/extra",
		},
		{
			name:   "directory-like request",
			target: "/cas/sha256/" + digest.Shard() + "/",
		},
		{
			name:   "missing blob",
			target: casTarget(digest),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.target, nil)
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			assert.Equal(t, http.StatusNotFound, response.Code)
		})
	}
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

func openTestCASStore(t *testing.T) *cas.Store {
	t.Helper()

	store, err := cas.Open(cas.Config{Dir: filepath.Join(t.TempDir(), "cas")})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return store
}

func putTestCASBlob(t *testing.T, store *cas.Store) cas.Digest {
	t.Helper()

	const content = "hello world"

	digest := digestForContent(t, content)
	_, err := store.Put(digest, strings.NewReader(content))
	require.NoError(t, err)

	return digest
}

func digestForContent(t *testing.T, content string) cas.Digest {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	digest, err := cas.ParseSHA256Digest(hex.EncodeToString(sum[:]))
	require.NoError(t, err)

	return digest
}

func casTarget(digest cas.Digest) string {
	return "/cas/sha256/" + digest.Shard() + "/" + digest.String()
}
