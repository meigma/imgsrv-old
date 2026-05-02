package tusupload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tus/tusd/v2/pkg/filelocker"
	"github.com/tus/tusd/v2/pkg/filestore"
	tusdhandler "github.com/tus/tusd/v2/pkg/handler"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

const (
	// BasePath is the mounted tus upload route.
	BasePath = "/api/uploads/tus/"

	defaultDirMode            = 0o700
	defaultFileMode           = 0o600
	defaultReconcileInterval  = 30 * time.Second
	backgroundWorkerCount     = 3
	generatedIDBytes          = 16
	generatedJobIDPrefix      = "job_"
	defaultSourceFilename     = "disk.qcow2"
	sourceFilenameMetadataKey = "filename"
	tusUploadSubdir           = "tus"
)

// Repository persists durable upload-session state.
type Repository interface {
	intake.Repository
}

// NowFunc returns the current time for durable state transitions.
type NowFunc func() time.Time

// Options configures the embedded local tus upload adapter.
type Options struct {
	// Repository persists durable upload-session state.
	Repository Repository

	// UploadDir is the upload-backend-owned local scratch root.
	UploadDir string

	// WorkingDir is the imgsrv/job-owned local processing directory.
	WorkingDir string

	// MaxUploadBytes limits uploaded qcow2 bytes when greater than zero.
	MaxUploadBytes int64

	// NewJobID returns a fresh publication job ID. Nil selects a random ID generator.
	NewJobID intake.NewJobIDFunc

	// Now returns the current time. Nil selects time.Now.
	Now NowFunc

	// ReconcileInterval controls periodic upload reconciliation. Zero selects a default.
	ReconcileInterval time.Duration

	// Logger receives upload hook and reconciliation logs. Nil selects a discard logger.
	Logger *slog.Logger
}

// Service exposes embedded tusd and maps completed uploads into imgsrv intake.
type Service struct {
	repository        Repository
	handler           http.Handler
	tusd              *tusdhandler.Handler
	reconciler        *intake.Reconciler
	reconcileMu       sync.Mutex
	lifecycleMu       sync.Mutex
	background        sync.WaitGroup
	stop              context.CancelFunc
	now               NowFunc
	reconcileInterval time.Duration
	logger            *slog.Logger
}

// NewService constructs an embedded local tus upload service.
func NewService(options Options) (*Service, error) {
	if options.Repository == nil {
		return nil, fmt.Errorf("%w: repository is required", intake.ErrInvalid)
	}
	if options.MaxUploadBytes < 0 {
		return nil, fmt.Errorf("%w: max upload bytes must be non-negative", intake.ErrInvalid)
	}
	realm, tusDir, err := prepareLocalRealm(options.UploadDir, options.WorkingDir)
	if err != nil {
		return nil, err
	}

	now := options.Now
	if now == nil {
		now = time.Now
	}
	newJobID := options.NewJobID
	if newJobID == nil {
		newJobID = randomJobID
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	reconcileInterval := options.ReconcileInterval
	if reconcileInterval == 0 {
		reconcileInterval = defaultReconcileInterval
	}
	if reconcileInterval < 0 {
		return nil, fmt.Errorf("%w: reconcile interval must be non-negative", intake.ErrInvalid)
	}

	localBackend := LocalBackend{store: filestore.New(tusDir)}
	claimer := intake.NewLocalSourceClaimer(realm)
	reconciler, err := intake.NewReconciler(intake.ReconcilerOptions{
		Repository: options.Repository,
		Claimer:    claimer,
		//nolint:exhaustive // This local adapter only owns tus uploads.
		Backends: map[intake.UploadBackendKind]intake.UploadBackend{
			intake.UploadBackendTus: localBackend,
		},
		NewJobID: newJobID,
	})
	if err != nil {
		return nil, err
	}

	composer := tusdhandler.NewStoreComposer()
	store := filestore.New(tusDir)
	store.DirModePerm = defaultDirMode
	store.FileModePerm = defaultFileMode
	store.UseIn(composer)
	filelocker.New(tusDir).UseIn(composer)

	service := &Service{
		repository:        options.Repository,
		reconciler:        reconciler,
		now:               func() time.Time { return now().UTC() },
		reconcileInterval: reconcileInterval,
		logger:            logger,
	}
	tusd, err := tusdhandler.NewHandler(tusdhandler.Config{
		StoreComposer:           composer,
		MaxSize:                 options.MaxUploadBytes,
		BasePath:                BasePath,
		DisableDownload:         true,
		DisableTermination:      true,
		DisableConcatenation:    true,
		NotifyCompleteUploads:   true,
		PreUploadCreateCallback: service.preCreate,
	})
	if err != nil {
		return nil, err
	}
	service.tusd = tusd
	service.handler = http.StripPrefix(strings.TrimSuffix(BasePath, "/"), tusd)

	return service, nil
}

func prepareLocalRealm(uploadDir string, workingDir string) (intake.ProcessingRealm, string, error) {
	if strings.TrimSpace(uploadDir) == "" {
		return intake.ProcessingRealm{}, "", fmt.Errorf("%w: upload directory is required", intake.ErrInvalid)
	}
	if strings.TrimSpace(workingDir) == "" {
		return intake.ProcessingRealm{}, "", fmt.Errorf("%w: working directory is required", intake.ErrInvalid)
	}
	resolvedUploadDir, err := filepath.Abs(uploadDir)
	if err != nil {
		return intake.ProcessingRealm{}, "", fmt.Errorf("resolve upload directory: %w", err)
	}
	resolvedWorkingDir, err := filepath.Abs(workingDir)
	if err != nil {
		return intake.ProcessingRealm{}, "", fmt.Errorf("resolve working directory: %w", err)
	}
	realm, err := intake.NewProcessingRealm(resolvedUploadDir, resolvedWorkingDir)
	if err != nil {
		return intake.ProcessingRealm{}, "", err
	}
	tusDir := filepath.Join(resolvedUploadDir, tusUploadSubdir)
	if mkdirErr := os.MkdirAll(tusDir, defaultDirMode); mkdirErr != nil {
		return intake.ProcessingRealm{}, "", fmt.Errorf("prepare tus upload directory: %w", mkdirErr)
	}

	return realm, tusDir, nil
}

// Handler returns the mounted tus upload handler.
func (service *Service) Handler() http.Handler {
	return service.handler
}

// Start launches upload completion and reconciliation wakeups.
func (service *Service) Start(ctx context.Context) {
	service.lifecycleMu.Lock()
	if service.stop != nil {
		service.lifecycleMu.Unlock()
		return
	}
	//nolint:gosec // The cancel function is stored and called by Shutdown.
	ctx, stop := context.WithCancel(ctx)
	service.stop = stop
	service.background.Add(backgroundWorkerCount)
	service.lifecycleMu.Unlock()

	go func() {
		defer service.background.Done()
		service.runCompletionWakeups(ctx)
	}()
	go func() {
		defer service.background.Done()
		service.runPeriodicReconciliation(ctx)
	}()
	go func() {
		defer service.background.Done()
		service.reconcileAndLog(ctx, "startup")
	}()
}

// Shutdown stops upload background work and waits until it exits.
func (service *Service) Shutdown(ctx context.Context) error {
	service.lifecycleMu.Lock()
	stop := service.stop
	service.lifecycleMu.Unlock()
	if stop != nil {
		stop()
	}

	done := make(chan struct{})
	go func() {
		service.background.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RunOnce runs one reconciliation pass.
func (service *Service) RunOnce(ctx context.Context) (intake.ReconcileResult, error) {
	return service.runOnceAt(ctx, service.now())
}

func (service *Service) runOnceAt(
	ctx context.Context,
	now time.Time,
) (intake.ReconcileResult, error) {
	service.reconcileMu.Lock()
	defer service.reconcileMu.Unlock()

	return service.reconciler.RunOnce(ctx, now)
}

func (service *Service) preCreate(
	hook tusdhandler.HookEvent,
) (tusdhandler.HTTPResponse, tusdhandler.FileInfoChanges, error) {
	sessionID := intake.UploadSessionID(hook.Upload.MetaData[intake.UploadMetadataSessionID])
	if err := sessionID.Validate(); err != nil {
		return tusdhandler.HTTPResponse{}, tusdhandler.FileInfoChanges{}, tusdhandler.NewError(
			"ERR_IMGSRV_INVALID_SESSION",
			"missing or invalid imgsrv upload session id",
			http.StatusBadRequest,
		)
	}
	if hook.Upload.SizeIsDeferred || hook.Upload.Size <= 0 {
		return tusdhandler.HTTPResponse{}, tusdhandler.FileInfoChanges{}, tusdhandler.NewError(
			"ERR_IMGSRV_INVALID_SIZE",
			"upload length must be known and greater than zero",
			http.StatusBadRequest,
		)
	}

	session, err := service.repository.GetUploadSession(hook.Context, sessionID)
	if err != nil {
		status := http.StatusInternalServerError
		message := "upload session lookup failed"
		if errors.Is(err, intake.ErrNotFound) {
			status = http.StatusBadRequest
			message = "upload session was not found"
		}

		return tusdhandler.HTTPResponse{}, tusdhandler.FileInfoChanges{}, tusdhandler.NewError(
			"ERR_IMGSRV_SESSION_LOOKUP",
			message,
			status,
		)
	}
	if session.State != intake.UploadSessionUploading {
		return tusdhandler.HTTPResponse{}, tusdhandler.FileInfoChanges{}, tusdhandler.NewError(
			"ERR_IMGSRV_SESSION_STATE",
			"upload session is not accepting bytes",
			http.StatusConflict,
		)
	}
	if session.BackendRef.Kind != intake.UploadBackendTus || session.BackendRef.ID != string(session.ID) {
		return tusdhandler.HTTPResponse{}, tusdhandler.FileInfoChanges{}, tusdhandler.NewError(
			"ERR_IMGSRV_SESSION_BACKEND",
			"upload session is not bound to tus",
			http.StatusConflict,
		)
	}

	metadata := tusdhandler.MetaData{
		intake.UploadMetadataSessionID: string(session.ID),
	}
	if filename := firstNonEmpty(
		hook.Upload.MetaData[intake.UploadMetadataSourceFilename],
		hook.Upload.MetaData[sourceFilenameMetadataKey],
	); filename != "" {
		metadata[intake.UploadMetadataSourceFilename] = filename
		metadata[sourceFilenameMetadataKey] = filename
	}

	return tusdhandler.HTTPResponse{}, tusdhandler.FileInfoChanges{
		ID:       string(session.ID),
		MetaData: metadata,
	}, nil
}

func (service *Service) runCompletionWakeups(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-service.tusd.CompleteUploads:
			if !ok {
				return
			}
			if event.Upload.IsPartial {
				continue
			}
			if err := service.handleComplete(ctx, event); err != nil {
				service.logger.ErrorContext(ctx, "tus completion wakeup failed", "error", err)
			}
		}
	}
}

func (service *Service) handleComplete(ctx context.Context, event tusdhandler.HookEvent) error {
	sessionID := intake.UploadSessionID(event.Upload.ID)
	if err := sessionID.Validate(); err != nil {
		return err
	}
	now := service.now()
	if _, err := service.repository.MarkUploadSessionFinished(ctx, intake.MarkUploadSessionFinishedInput{
		ID:         sessionID,
		FinishedAt: now,
	}); err != nil && !errors.Is(err, intake.ErrConflict) {
		return err
	}
	_, err := service.runOnceAt(ctx, now)

	return err
}

func (service *Service) runPeriodicReconciliation(ctx context.Context) {
	ticker := time.NewTicker(service.reconcileInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			service.reconcileAndLog(ctx, "periodic")
		}
	}
}

func (service *Service) reconcileAndLog(ctx context.Context, reason string) {
	result, err := service.RunOnce(ctx)
	if err != nil {
		service.logger.ErrorContext(ctx, "upload reconciliation failed", "reason", reason, "error", err)
		return
	}
	if result.Claimed > 0 || result.Abandoned > 0 || result.Retried > 0 {
		service.logger.InfoContext(
			ctx,
			"upload reconciliation completed",
			"reason",
			reason,
			"claimed",
			result.Claimed,
			"abandoned",
			result.Abandoned,
			"retried",
			result.Retried,
		)
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}

	return ""
}

func randomJobID() (catalog.JobID, error) {
	var randomBytes [generatedIDBytes]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return "", err
	}

	return catalog.JobID(generatedJobIDPrefix + hex.EncodeToString(randomBytes[:])), nil
}
