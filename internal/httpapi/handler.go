package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/felixge/httpsnoop"

	"github.com/meigma/imgsrv/internal/intake"
	"github.com/meigma/imgsrv/internal/storage"
	"github.com/meigma/imgsrv/internal/telemetry"
	"github.com/meigma/imgsrv/internal/upload"
)

const (
	problemMediaType     = "application/problem+json"
	defaultTusUploadPath = "/api/uploads/tus/"
)

// HandlerOptions configures the HTTP API adapter.
type HandlerOptions struct {
	// Logger receives HTTP access logs. Nil selects a discard logger.
	Logger *slog.Logger

	// Telemetry instruments HTTP requests. Nil disables OpenTelemetry wrapping.
	Telemetry *telemetry.Telemetry

	// ServeCAS enables direct CAS blob serving when StorageStore is configured.
	ServeCAS bool

	// StorageStore opens immutable published images for direct HTTP serving.
	StorageStore storage.Store

	// PublicationUploads accepts publisher image uploads. Nil leaves POST /api/images scaffolded.
	PublicationUploads PublicationUploadService

	// TusUploads handles resumable upload bytes. Nil leaves /api/uploads/tus/ unregistered.
	TusUploads http.Handler

	// TusUploadPath is the path clients use to create tus uploads.
	TusUploadPath string
}

// PublicationUploadService creates and looks up publisher upload sessions.
type PublicationUploadService interface {
	Create(context.Context, upload.CreateInput) (upload.CreatedSession, error)
	Get(context.Context, intake.UploadSessionID) (upload.SessionStatus, error)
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
	tusUploadPath := options.TusUploadPath
	if tusUploadPath == "" {
		tusUploadPath = defaultTusUploadPath
	}
	if options.PublicationUploads != nil {
		mux.HandleFunc("POST /api/images", createImage(options.PublicationUploads, tusUploadPath))
		mux.HandleFunc("GET /api/uploads/{upload_session_id}", getUploadSession(options.PublicationUploads))
	} else {
		mux.HandleFunc("POST /api/images", notImplemented)
	}
	if options.TusUploads != nil {
		mux.Handle("/api/uploads/tus/", options.TusUploads)
	}
	mux.HandleFunc("GET /api/images/{image_variant_id}", notImplemented)
	mux.HandleFunc("GET /api/jobs/{job_id}", notImplemented)
	mux.HandleFunc("GET /streams/v1/index.json", notImplemented)
	mux.HandleFunc("GET /streams/v1/images.json", notImplemented)
	if options.ServeCAS && options.StorageStore != nil {
		mux.HandleFunc("GET /cas/sha256/{prefix}/{digest}", serveCASBlob(options.StorageStore))
	}

	handler := logRequests(options.Logger, mux)

	return options.Telemetry.WrapHTTPHandler(handler)
}

func writeProblem(writer http.ResponseWriter, _ *http.Request, problem Problem) {
	writer.Header().Set("Content-Type", problemMediaType)
	writer.WriteHeader(problem.Status)

	if err := json.NewEncoder(writer).Encode(problem); err != nil {
		return
	}
}

// logRequests wraps next with [httpsnoop.CaptureMetrics] so every optional
// [http.ResponseWriter] interface ([io.ReaderFrom], [http.Flusher], [http.Hijacker],
// [http.Pusher]) is preserved downstream. Preserving [io.ReaderFrom] in particular
// lets [http.ServeContent] reach (*[net.TCPConn]).ReadFrom for sendfile/splice on
// the CAS serving path.
func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		metrics := httpsnoop.CaptureMetrics(next, writer, request)

		logger.LogAttrs(
			request.Context(),
			logLevelForStatus(metrics.Code),
			"http request",
			slog.String("method", request.Method),
			slog.String("path", request.URL.RequestURI()),
			slog.Int("status", metrics.Code),
			slog.Int64("bytes", metrics.Written),
			slog.Duration("duration", metrics.Duration),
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
