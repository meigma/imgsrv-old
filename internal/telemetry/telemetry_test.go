package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewExposesPrometheusMetricsHandler(t *testing.T) {
	providers, err := New(context.Background(), Config{
		ServiceName:    "imgsrv-test",
		ServiceVersion: "v1.2.3",
		MetricsPath:    "/metrics",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, providers.Shutdown(context.Background()))
	})

	counter, err := providers.Meter("github.com/meigma/imgsrv/internal/telemetry_test").
		Int64Counter("imgsrv_test_events")
	require.NoError(t, err)
	counter.Add(context.Background(), 1)

	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	response := httptest.NewRecorder()

	providers.MetricsHandler.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), "imgsrv_test_events")
	assert.Contains(t, response.Body.String(), `service_name="imgsrv-test"`)
	assert.Contains(t, response.Body.String(), `service_version="v1.2.3"`)
}

func TestNewRejectsMetricsPathWithoutLeadingSlash(t *testing.T) {
	_, err := New(context.Background(), Config{MetricsPath: "metrics"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "must start with /")
}

func TestWrapHTTPHandlerInstrumentsRequestMetrics(t *testing.T) {
	providers, err := New(context.Background(), Config{MetricsPath: "/metrics"})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, providers.Shutdown(context.Background()))
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ready", func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusNoContent)
	})
	handler := providers.WrapHTTPHandler(mux)

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ready", nil))

	metricsResponse := httptest.NewRecorder()
	providers.MetricsHandler.ServeHTTP(metricsResponse, httptest.NewRequest(http.MethodGet, "/metrics", nil))

	require.Equal(t, http.StatusOK, metricsResponse.Code)
	assert.True(t, strings.Contains(metricsResponse.Body.String(), "http_server") ||
		strings.Contains(metricsResponse.Body.String(), "http.server"))
}
