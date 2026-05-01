package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "gocloud.dev/blob/memblob" // register mem:// CAS blob URLs for HTTP tests.

	"github.com/meigma/imgsrv/internal/cas"
)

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
	assert.Equal(t, `"`+digest.String()+`"`, response.Header().Get("ETag"))
	assert.Empty(t, response.Header().Get("Last-Modified"))
}

func TestStaticCASRouteHandlesIfNoneMatch(t *testing.T) {
	store := openTestCASStore(t)
	digest := putTestCASBlob(t, store)
	handler := NewHandler(HandlerOptions{
		ServeCAS: true,
		CASStore: store,
	})
	request := httptest.NewRequest(http.MethodGet, casTarget(digest), nil)
	request.Header.Set("If-None-Match", `"`+digest.String()+`"`)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusNotModified, response.Code)
	assert.Empty(t, response.Body.String())
	assert.Equal(t, `"`+digest.String()+`"`, response.Header().Get("ETag"))
}

func TestStaticCASRouteIgnoresStaleIfNoneMatch(t *testing.T) {
	store := openTestCASStore(t)
	digest := putTestCASBlob(t, store)
	stale := digestForContent(t, "different content")
	handler := NewHandler(HandlerOptions{
		ServeCAS: true,
		CASStore: store,
	})
	request := httptest.NewRequest(http.MethodGet, casTarget(digest), nil)
	request.Header.Set("If-None-Match", `"`+stale.String()+`"`)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, "hello world", response.Body.String())
	assert.Equal(t, `"`+digest.String()+`"`, response.Header().Get("ETag"))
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

func openTestCASStore(t *testing.T) cas.Store {
	t.Helper()

	store, err := cas.Open(context.Background(), cas.Config{BlobURL: "mem://"})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return store
}

func putTestCASBlob(t *testing.T, store cas.Store) cas.Digest {
	t.Helper()

	const content = "hello world"

	digest := digestForContent(t, content)
	sourcePath := filepath.Join(t.TempDir(), "staged-blob")
	require.NoError(t, os.WriteFile(sourcePath, []byte(content), 0o600))
	_, err := store.Promote(context.Background(), sourcePath, digest)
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
