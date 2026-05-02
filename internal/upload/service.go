package upload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

const (
	metadataPartName         = "metadata"
	qcow2PartName            = "qcow2"
	qcow2StagedName          = "disk.qcow2"
	maxMetadataBytes         = 1 << 20
	generatedIDBytes         = 16
	generatedIDPrefix        = "job_"
	generatedSessionIDPrefix = "upl_"
	defaultFileMode          = 0o600
	defaultDirMode           = 0o755
	defaultUploadRoot        = "uploads"
	defaultWorkingRoot       = "working"
	defaultSessionTTL        = 24 * time.Hour
)

var (
	// ErrInvalidInput reports a malformed or unsupported upload request.
	ErrInvalidInput = errors.New("upload: invalid input")

	// ErrTooLarge reports that a configured upload size limit was exceeded.
	ErrTooLarge = errors.New("upload: too large")
)

// Repository persists durable upload sessions and claimed publication jobs.
type Repository interface {
	intake.Repository
}

// NewJobIDFunc returns a new service-owned job ID.
type NewJobIDFunc func() (catalog.JobID, error)

// NewUploadSessionIDFunc returns a new service-owned upload session ID.
type NewUploadSessionIDFunc func() (intake.UploadSessionID, error)

// NowFunc returns the current time for catalog records.
type NowFunc func() time.Time

// Options configures the upload intake service.
type Options struct {
	// Repository persists queued publication jobs and accepted source artifacts.
	Repository Repository

	// UploadDir is the upload-backend-owned local scratch directory.
	UploadDir string

	// WorkingDir is the imgsrv/job-owned local processing directory.
	WorkingDir string

	// MaxUploadBytes limits uploaded qcow2 bytes when greater than zero.
	MaxUploadBytes int64

	// NewJobID returns a fresh job ID. Nil selects a random ID generator.
	NewJobID NewJobIDFunc

	// NewUploadSessionID returns a fresh upload session ID. Nil selects a random ID generator.
	NewUploadSessionID NewUploadSessionIDFunc

	// Now returns the current time. Nil selects time.Now.
	Now NowFunc

	// UploadSessionTTL controls when unfinished multipart sessions can be abandoned.
	UploadSessionTTL time.Duration
}

// Service accepts publisher uploads into durable source artifacts and catalog job state.
type Service struct {
	repository     Repository
	realm          intake.ProcessingRealm
	claimer        intake.SourceClaimer
	maxUploadBytes int64
	newJobID       NewJobIDFunc
	newSessionID   NewUploadSessionIDFunc
	now            NowFunc
	sessionTTL     time.Duration
}

// AcceptedUpload describes the queued publication job and accepted source artifact.
type AcceptedUpload struct {
	// Job is the queued publication job.
	Job catalog.PublicationJob

	// Source is the accepted source artifact recorded for the job.
	Source catalog.AcceptedSourceArtifact
}

type publishMetadata struct {
	ReleaseName  string `json:"release_name"`
	Version      string `json:"version"`
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

type acceptedParts struct {
	metadataJSON []byte
	completed    intake.CompletedUpload
}

type acceptedPartsState struct {
	parts        acceptedParts
	metadataSeen bool
	uploadSeen   bool
}

// NewService constructs an upload intake service.
func NewService(options Options) (*Service, error) {
	if options.Repository == nil {
		return nil, fmt.Errorf("%w: repository is required", ErrInvalidInput)
	}
	uploadDir := options.UploadDir
	if uploadDir == "" {
		uploadDir = defaultUploadRoot
	}
	uploadDir, err := filepath.Abs(uploadDir)
	if err != nil {
		return nil, fmt.Errorf("resolve upload directory: %w", err)
	}
	workingDir := options.WorkingDir
	if workingDir == "" {
		workingDir = defaultWorkingRoot
	}
	workingDir, err = filepath.Abs(workingDir)
	if err != nil {
		return nil, fmt.Errorf("resolve working directory: %w", err)
	}
	realm, err := intake.NewProcessingRealm(uploadDir, workingDir)
	if err != nil {
		return nil, err
	}
	if options.MaxUploadBytes < 0 {
		return nil, fmt.Errorf("%w: max upload bytes must be non-negative", ErrInvalidInput)
	}
	newJobID := options.NewJobID
	if newJobID == nil {
		newJobID = randomJobID
	}
	newSessionID := options.NewUploadSessionID
	if newSessionID == nil {
		newSessionID = randomUploadSessionID
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	sessionTTL := options.UploadSessionTTL
	if sessionTTL == 0 {
		sessionTTL = defaultSessionTTL
	}
	if sessionTTL < 0 {
		return nil, fmt.Errorf("%w: upload session ttl must be non-negative", ErrInvalidInput)
	}

	return &Service{
		repository:     options.Repository,
		realm:          realm,
		claimer:        intake.NewLocalSourceClaimer(realm),
		maxUploadBytes: options.MaxUploadBytes,
		newJobID:       newJobID,
		newSessionID:   newSessionID,
		now:            now,
		sessionTTL:     sessionTTL,
	}, nil
}

// Accept reads one multipart upload, records its qcow2 file as an accepted source artifact, and queues a publication job.
func (service *Service) Accept(ctx context.Context, reader *multipart.Reader) (AcceptedUpload, error) {
	if reader == nil {
		return AcceptedUpload{}, fmt.Errorf("%w: multipart reader is required", ErrInvalidInput)
	}
	sessionID, jobID, err := service.newUploadAndJobIDs()
	if err != nil {
		return AcceptedUpload{}, err
	}

	uploadDir := filepath.Join(string(service.realm.UploadDir), "multipart", string(sessionID))
	stagedPath := filepath.Join(uploadDir, qcow2StagedName)
	workingJobDir := filepath.Join(string(service.realm.WorkingDir), "jobs", string(jobID))
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			_ = os.RemoveAll(uploadDir)
			_ = os.RemoveAll(workingJobDir)
		}
	}()

	parts, err := service.acceptParts(ctx, reader, uploadDir, stagedPath)
	if err != nil {
		return AcceptedUpload{}, err
	}
	identity, err := identityFromMetadata(parts.metadataJSON)
	if err != nil {
		return AcceptedUpload{}, err
	}
	createdAt := service.now().UTC()
	intent := intake.PublicationIntent{
		Identity:            identity,
		Format:              catalog.ImageFormatQCOW2,
		PublishMetadataJSON: string(parts.metadataJSON),
	}
	backendRef := intake.UploadBackendRef{
		Kind: intake.UploadBackendMultipart,
		ID:   string(sessionID),
	}
	session, err := service.repository.CreateUploadSession(ctx, intake.CreateUploadSessionInput{
		ID:         sessionID,
		BackendRef: backendRef,
		Intent:     intent,
		ExpiresAt:  createdAt.Add(service.sessionTTL),
		CreatedAt:  createdAt,
	})
	if err != nil {
		return AcceptedUpload{}, err
	}
	cleanupOnError = false
	session, err = service.repository.MarkUploadSessionFinished(ctx, intake.MarkUploadSessionFinishedInput{
		ID:         session.ID,
		FinishedAt: createdAt,
	})
	if err != nil {
		return AcceptedUpload{}, err
	}
	session, err = service.repository.BeginUploadSessionClaim(ctx, intake.BeginUploadSessionClaimInput{
		ID:         session.ID,
		ClaimingAt: createdAt,
	})
	if err != nil {
		return AcceptedUpload{}, err
	}
	completed := parts.completed
	completed.SessionID = sessionID
	completed.BackendRef = backendRef
	working, err := service.claimer.Claim(ctx, intake.ClaimSourceInput{
		Session:   session,
		Completed: completed,
		JobID:     jobID,
	})
	if err != nil {
		return AcceptedUpload{}, err
	}
	source := working.AcceptedSourceArtifact()
	job, err := service.repository.ClaimUploadSessionWithJobAndSource(
		ctx,
		intake.ClaimUploadSessionWithJobAndSourceInput{
			SessionID: sessionID,
			Job: catalog.CreatePublicationJobInput{
				ID:                  jobID,
				Identity:            identity,
				Format:              catalog.ImageFormatQCOW2,
				PublishMetadataJSON: string(parts.metadataJSON),
				CreatedAt:           createdAt,
			},
			Source:    source,
			ClaimedAt: createdAt,
		},
	)
	if err != nil {
		shouldClean, claimErr := service.handleClaimFailure(ctx, sessionID, createdAt, err)
		cleanupOnError = shouldClean

		return AcceptedUpload{}, claimErr
	}
	_ = os.RemoveAll(uploadDir)

	return AcceptedUpload{Job: job, Source: source}, nil
}

func (service *Service) handleClaimFailure(
	ctx context.Context,
	sessionID intake.UploadSessionID,
	failedAt time.Time,
	err error,
) (bool, error) {
	if !errors.Is(err, catalog.ErrActivePublication) {
		return false, err
	}

	_, abandonErr := service.repository.AbandonUploadSession(ctx, intake.AbandonUploadSessionInput{
		ID:          sessionID,
		AbandonedAt: failedAt,
	})
	if abandonErr != nil {
		return false, fmt.Errorf("abandon upload session after active publication conflict: %w", abandonErr)
	}

	return true, err
}

func (service *Service) newUploadAndJobIDs() (intake.UploadSessionID, catalog.JobID, error) {
	sessionID, idErr := service.newSessionID()
	if idErr != nil {
		return "", "", fmt.Errorf("generate upload session id: %w", idErr)
	}
	if validateErr := sessionID.Validate(); validateErr != nil {
		return "", "", validateErr
	}
	jobID, idErr := service.newJobID()
	if idErr != nil {
		return "", "", fmt.Errorf("generate job id: %w", idErr)
	}
	if validateErr := jobID.Validate(); validateErr != nil {
		return "", "", validateErr
	}

	return sessionID, jobID, nil
}

func (service *Service) acceptParts(
	ctx context.Context,
	reader *multipart.Reader,
	uploadDir string,
	stagedPath string,
) (acceptedParts, error) {
	var state acceptedPartsState

	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			return acceptedParts{}, fmt.Errorf("%w: read multipart part: %w", ErrInvalidInput, partErr)
		}
		if err := service.acceptPart(ctx, part, uploadDir, stagedPath, &state); err != nil {
			return acceptedParts{}, err
		}
	}

	return state.result()
}

func (service *Service) acceptPart(
	ctx context.Context,
	part *multipart.Part,
	uploadDir string,
	stagedPath string,
	state *acceptedPartsState,
) error {
	switch part.FormName() {
	case metadataPartName:
		return state.acceptMetadata(part)
	case qcow2PartName:
		return service.acceptQCOW2(ctx, part, uploadDir, stagedPath, state)
	default:
		return fmt.Errorf("%w: unsupported multipart part %q", ErrInvalidInput, part.FormName())
	}
}

func (state *acceptedPartsState) acceptMetadata(part *multipart.Part) error {
	if state.metadataSeen {
		return fmt.Errorf("%w: duplicate metadata part", ErrInvalidInput)
	}
	metadataJSON, err := readMetadataPart(part)
	if err != nil {
		return err
	}
	state.parts.metadataJSON = metadataJSON
	state.metadataSeen = true

	return nil
}

func (service *Service) acceptQCOW2(
	ctx context.Context,
	part *multipart.Part,
	uploadDir string,
	stagedPath string,
	state *acceptedPartsState,
) error {
	if state.uploadSeen {
		return fmt.Errorf("%w: duplicate qcow2 part", ErrInvalidInput)
	}
	completed, err := service.stageQCOW2(ctx, uploadDir, stagedPath, part)
	if err != nil {
		return err
	}
	state.parts.completed = completed
	state.uploadSeen = true

	return nil
}

func (state *acceptedPartsState) result() (acceptedParts, error) {
	if !state.metadataSeen {
		return acceptedParts{}, fmt.Errorf("%w: metadata part is required", ErrInvalidInput)
	}
	if !state.uploadSeen {
		return acceptedParts{}, fmt.Errorf("%w: qcow2 part is required", ErrInvalidInput)
	}

	return state.parts, nil
}

func readMetadataPart(part *multipart.Part) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(part, maxMetadataBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read metadata: %w", ErrInvalidInput, err)
	}
	if len(payload) > maxMetadataBytes {
		return nil, fmt.Errorf("%w: metadata part exceeds %d bytes", ErrInvalidInput, maxMetadataBytes)
	}
	if len(strings.TrimSpace(string(payload))) == 0 {
		return nil, fmt.Errorf("%w: metadata part is empty", ErrInvalidInput)
	}

	return payload, nil
}

func identityFromMetadata(metadataJSON []byte) (catalog.VariantIdentity, error) {
	var metadata publishMetadata
	if err := json.Unmarshal(metadataJSON, &metadata); err != nil {
		return catalog.VariantIdentity{}, fmt.Errorf("%w: decode metadata json: %w", ErrInvalidInput, err)
	}
	identity := catalog.VariantIdentity{
		ReleaseName:  metadata.ReleaseName,
		Version:      metadata.Version,
		OS:           metadata.OS,
		Architecture: metadata.Architecture,
		Variant:      metadata.Variant,
	}
	if err := identity.Validate(); err != nil {
		return catalog.VariantIdentity{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}

	return identity, nil
}

func (service *Service) stageQCOW2(
	_ context.Context,
	uploadDir string,
	stagedPath string,
	part *multipart.Part,
) (intake.CompletedUpload, error) {
	if part.FileName() == "" {
		return intake.CompletedUpload{}, fmt.Errorf("%w: qcow2 filename is required", ErrInvalidInput)
	}
	if err := os.MkdirAll(uploadDir, defaultDirMode); err != nil {
		return intake.CompletedUpload{}, fmt.Errorf("create multipart upload directory: %w", err)
	}

	file, err := os.OpenFile(stagedPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, defaultFileMode)
	if err != nil {
		return intake.CompletedUpload{}, fmt.Errorf("create staged qcow2: %w", err)
	}
	sizeBytes, stageErr := copyUpload(file, part, service.maxUploadBytes)
	closeErr := file.Close()
	if stageErr != nil {
		return intake.CompletedUpload{}, stageErr
	}
	if closeErr != nil {
		return intake.CompletedUpload{}, fmt.Errorf("close staged qcow2: %w", closeErr)
	}

	return intake.CompletedUpload{
		LocalPath:      intake.LocalUploadPath(stagedPath),
		SourceFilename: filepath.Base(filepath.ToSlash(part.FileName())),
		SizeBytes:      sizeBytes,
	}, nil
}

func copyUpload(file *os.File, source io.Reader, maxUploadBytes int64) (int64, error) {
	reader := source
	if maxUploadBytes > 0 {
		reader = io.LimitReader(source, maxUploadBytes+1)
	}
	written, err := io.Copy(file, reader)
	if err != nil {
		return 0, fmt.Errorf("write staged qcow2: %w", err)
	}
	if maxUploadBytes > 0 && written > maxUploadBytes {
		return 0, fmt.Errorf("%w: qcow2 exceeds %d bytes", ErrTooLarge, maxUploadBytes)
	}
	if written == 0 {
		return 0, fmt.Errorf("%w: qcow2 part is empty", ErrInvalidInput)
	}
	if err := file.Sync(); err != nil {
		return 0, fmt.Errorf("sync staged qcow2: %w", err)
	}

	return written, nil
}

func randomJobID() (catalog.JobID, error) {
	var randomBytes [generatedIDBytes]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return "", err
	}

	return catalog.JobID(generatedIDPrefix + hex.EncodeToString(randomBytes[:])), nil
}

func randomUploadSessionID() (intake.UploadSessionID, error) {
	var randomBytes [generatedIDBytes]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return "", err
	}

	return intake.UploadSessionID(generatedSessionIDPrefix + hex.EncodeToString(randomBytes[:])), nil
}
