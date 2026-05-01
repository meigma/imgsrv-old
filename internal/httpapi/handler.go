package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/telemetry"
)

const (
	notImplementedProblemType = "https://imgsrv.meigma.dev/problems/not-implemented"
	immutableCacheControl     = "public, max-age=31536000, immutable"
	octetStreamMediaType      = "application/octet-stream"
	problemMediaType          = "application/problem+json"
)

// HandlerOptions configures the HTTP API adapter.
type HandlerOptions struct {
	// Logger receives HTTP access logs. Nil selects a discard logger.
	Logger *slog.Logger

	// Telemetry instruments HTTP requests. Nil disables OpenTelemetry wrapping.
	Telemetry *telemetry.Telemetry

	// ServeCAS enables direct CAS blob serving when CASStore is configured.
	ServeCAS bool

	// CASStore opens immutable blobs for direct HTTP serving.
	CASStore *cas.Store
}

// Problem describes an RFC 9457 problem detail response.
type Problem struct {
	// Type identifies the problem kind as a URI reference.
	Type string `json:"type"`

	// Title is a short human-readable summary of the problem kind.
	Title string `json:"title"`

	// Status is the HTTP status code generated for this occurrence.
	Status int `json:"status"`

	// Detail is a human-readable explanation specific to this occurrence.
	Detail string `json:"detail"`

	// Instance identifies the request URI for this occurrence.
	Instance string `json:"instance"`
}

// NewHandler constructs the v1 HTTP API routes.
func NewHandler(options HandlerOptions) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/images", notImplemented)
	mux.HandleFunc("GET /api/images/{image_id}", notImplemented)
	mux.HandleFunc("GET /api/jobs/{job_id}", notImplemented)
	mux.HandleFunc("GET /streams/v1/index.json", notImplemented)
	mux.HandleFunc("GET /streams/v1/images.json", notImplemented)
	if options.ServeCAS && options.CASStore != nil {
		mux.HandleFunc("GET /cas/sha256/{prefix}/{digest}", serveCASBlob(options.CASStore))
	}

	handler := logRequests(options.Logger, mux)

	return options.Telemetry.WrapHTTPHandler(handler)
}

func serveCASBlob(store *cas.Store) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		digest, err := cas.ParseSHA256Digest(request.PathValue("digest"))
		if err != nil || request.PathValue("prefix") != digest.Shard() {
			http.NotFound(writer, request)

			return
		}

		file, err := store.OpenBlob(digest)
		if err != nil {
			if cas.IsNotFound(err) || cas.IsNonRegular(err) || cas.IsInvalidDigest(err) {
				http.NotFound(writer, request)

				return
			}

			http.Error(writer, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)

			return
		}
		defer closeBlob(file)

		info, err := file.Stat()
		if err != nil {
			http.Error(writer, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)

			return
		}

		writer.Header().Set("Cache-Control", immutableCacheControl)
		writer.Header().Set("Content-Type", octetStreamMediaType)
		http.ServeContent(writer, request, digest.String(), info.ModTime(), file)
	}
}

func notImplemented(writer http.ResponseWriter, request *http.Request) {
	writeProblem(writer, request, Problem{
		Type:     notImplementedProblemType,
		Title:    http.StatusText(http.StatusNotImplemented),
		Status:   http.StatusNotImplemented,
		Detail:   "This endpoint is scaffolded but not implemented yet.",
		Instance: request.URL.RequestURI(),
	})
}

func writeProblem(writer http.ResponseWriter, _ *http.Request, problem Problem) {
	writer.Header().Set("Content-Type", problemMediaType)
	writer.WriteHeader(problem.Status)

	if err := json.NewEncoder(writer).Encode(problem); err != nil {
		return
	}
}

func closeBlob(file interface{ Close() error }) {
	_ = file.Close()
}

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		startedAt := time.Now()
		recorder := &responseRecorder{ResponseWriter: writer}

		next.ServeHTTP(recorder, request)

		status := recorder.statusCode()
		logger.LogAttrs(
			request.Context(),
			logLevelForStatus(status),
			"http request",
			slog.String("method", request.Method),
			slog.String("path", request.URL.RequestURI()),
			slog.Int("status", status),
			slog.Int("bytes", recorder.bytes),
			slog.Duration("duration", time.Since(startedAt)),
			slog.String("remote_addr", request.RemoteAddr),
			slog.String("user_agent", request.UserAgent()),
		)
	})
}

func logLevelForStatus(status int) slog.Level {
	switch {
	case status >= http.StatusInternalServerError:
		return slog.LevelError
	case status >= http.StatusBadRequest:
		return slog.LevelWarn
	default:
		return slog.LevelInfo
	}
}

type responseRecorder struct {
	http.ResponseWriter

	status int
	bytes  int
}

func (recorder *responseRecorder) WriteHeader(status int) {
	if recorder.status != 0 {
		return
	}

	recorder.status = status
	recorder.ResponseWriter.WriteHeader(status)
}

func (recorder *responseRecorder) Write(body []byte) (int, error) {
	if recorder.status == 0 {
		recorder.WriteHeader(http.StatusOK)
	}

	written, err := recorder.ResponseWriter.Write(body)
	recorder.bytes += written

	return written, err
}

func (recorder *responseRecorder) statusCode() int {
	if recorder.status == 0 {
		return http.StatusOK
	}

	return recorder.status
}
