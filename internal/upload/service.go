package upload

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime/multipart"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const (
	metadataPartName   = "metadata"
	qcow2PartName      = "qcow2"
	qcow2StagedName    = "disk.qcow2"
	maxMetadataBytes   = 1 << 20
	generatedIDBytes   = 16
	generatedIDPrefix  = "job_"
	defaultFileMode    = 0o600
	defaultDirMode     = 0o755
	defaultStagingRoot = "staging"
)

var (
	// ErrInvalidInput reports a malformed or unsupported upload request.
	ErrInvalidInput = errors.New("upload: invalid input")

	// ErrTooLarge reports that a configured upload size limit was exceeded.
	ErrTooLarge = errors.New("upload: too large")
)

// Repository persists accepted publication uploads.
type Repository interface {
	CreatePublicationJobWithUpload(
		context.Context,
		catalog.CreatePublicationJobWithUploadInput,
	) (catalog.PublicationJob, error)
}

// NewJobIDFunc returns a new service-owned job ID.
type NewJobIDFunc func() (catalog.JobID, error)

// NowFunc returns the current time for catalog records.
type NowFunc func() time.Time

// Options configures the upload intake service.
type Options struct {
	// Repository persists queued publication jobs and accepted uploads.
	Repository Repository

	// StagingDir is the root directory for service-owned staged uploads.
	StagingDir string

	// MaxUploadBytes limits uploaded qcow2 bytes when greater than zero.
	MaxUploadBytes int64

	// NewJobID returns a fresh job ID. Nil selects a random ID generator.
	NewJobID NewJobIDFunc

	// Now returns the current time. Nil selects time.Now.
	Now NowFunc
}

// Service accepts publisher uploads into durable staging and catalog job state.
type Service struct {
	repository     Repository
	stagingDir     string
	maxUploadBytes int64
	newJobID       NewJobIDFunc
	now            NowFunc
}

// AcceptedUpload describes the queued publication job and staged source upload.
type AcceptedUpload struct {
	// Job is the queued publication job.
	Job catalog.PublicationJob

	// Upload is the staged source upload recorded for the job.
	Upload catalog.PublicationJobUpload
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
	upload       catalog.PublicationJobUpload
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
	stagingDir := options.StagingDir
	if stagingDir == "" {
		stagingDir = defaultStagingRoot
	}
	if options.MaxUploadBytes < 0 {
		return nil, fmt.Errorf("%w: max upload bytes must be non-negative", ErrInvalidInput)
	}
	newJobID := options.NewJobID
	if newJobID == nil {
		newJobID = randomJobID
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}

	return &Service{
		repository:     options.Repository,
		stagingDir:     stagingDir,
		maxUploadBytes: options.MaxUploadBytes,
		newJobID:       newJobID,
		now:            now,
	}, nil
}

// Accept reads one multipart upload, stages its qcow2 file, and records a queued publication job.
func (service *Service) Accept(ctx context.Context, reader *multipart.Reader) (AcceptedUpload, error) {
	if reader == nil {
		return AcceptedUpload{}, fmt.Errorf("%w: multipart reader is required", ErrInvalidInput)
	}
	jobID, idErr := service.newJobID()
	if idErr != nil {
		return AcceptedUpload{}, fmt.Errorf("generate job id: %w", idErr)
	}
	if validateErr := jobID.Validate(); validateErr != nil {
		return AcceptedUpload{}, validateErr
	}

	jobDir := filepath.Join(service.stagingDir, "jobs", string(jobID))
	stagedPath := filepath.Join(jobDir, qcow2StagedName)
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(jobDir)
		}
	}()

	parts, err := service.acceptParts(ctx, reader, jobDir, stagedPath)
	if err != nil {
		return AcceptedUpload{}, err
	}
	identity, err := identityFromMetadata(parts.metadataJSON)
	if err != nil {
		return AcceptedUpload{}, err
	}
	createdAt := service.now().UTC()
	job, err := service.repository.CreatePublicationJobWithUpload(ctx, catalog.CreatePublicationJobWithUploadInput{
		Job: catalog.CreatePublicationJobInput{
			ID:                  jobID,
			Identity:            identity,
			Format:              catalog.ImageFormatQCOW2,
			StagingPath:         jobDir,
			PublishMetadataJSON: string(parts.metadataJSON),
			CreatedAt:           createdAt,
		},
		Upload: parts.upload,
	})
	if err != nil {
		return AcceptedUpload{}, err
	}
	committed = true

	return AcceptedUpload{Job: job, Upload: parts.upload}, nil
}

func (service *Service) acceptParts(
	ctx context.Context,
	reader *multipart.Reader,
	jobDir string,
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
		if err := service.acceptPart(ctx, part, jobDir, stagedPath, &state); err != nil {
			return acceptedParts{}, err
		}
	}

	return state.result()
}

func (service *Service) acceptPart(
	ctx context.Context,
	part *multipart.Part,
	jobDir string,
	stagedPath string,
	state *acceptedPartsState,
) error {
	switch part.FormName() {
	case metadataPartName:
		return state.acceptMetadata(part)
	case qcow2PartName:
		return service.acceptQCOW2(ctx, part, jobDir, stagedPath, state)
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
	jobDir string,
	stagedPath string,
	state *acceptedPartsState,
) error {
	if state.uploadSeen {
		return fmt.Errorf("%w: duplicate qcow2 part", ErrInvalidInput)
	}
	upload, err := service.stageQCOW2(ctx, jobDir, stagedPath, part)
	if err != nil {
		return err
	}
	state.parts.upload = upload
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
	jobDir string,
	stagedPath string,
	part *multipart.Part,
) (catalog.PublicationJobUpload, error) {
	if part.FileName() == "" {
		return catalog.PublicationJobUpload{}, fmt.Errorf("%w: qcow2 filename is required", ErrInvalidInput)
	}
	if err := os.MkdirAll(jobDir, defaultDirMode); err != nil {
		return catalog.PublicationJobUpload{}, fmt.Errorf("create job staging directory: %w", err)
	}

	file, err := os.OpenFile(stagedPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, defaultFileMode)
	if err != nil {
		return catalog.PublicationJobUpload{}, fmt.Errorf("create staged qcow2: %w", err)
	}
	hasher := sha256.New()
	sizeBytes, stageErr := copyUpload(file, part, hasher, service.maxUploadBytes)
	closeErr := file.Close()
	if stageErr != nil {
		return catalog.PublicationJobUpload{}, stageErr
	}
	if closeErr != nil {
		return catalog.PublicationJobUpload{}, fmt.Errorf("close staged qcow2: %w", closeErr)
	}
	digest, err := cas.ParseSHA256Digest(hex.EncodeToString(hasher.Sum(nil)))
	if err != nil {
		return catalog.PublicationJobUpload{}, fmt.Errorf("parse staged qcow2 digest: %w", err)
	}

	return catalog.PublicationJobUpload{
		Format:         catalog.ImageFormatQCOW2,
		SourceFilename: path.Base(filepath.ToSlash(part.FileName())),
		StagingPath:    stagedPath,
		SourceSHA256:   digest,
		SizeBytes:      sizeBytes,
	}, nil
}

func copyUpload(file *os.File, source io.Reader, digest hash.Hash, maxUploadBytes int64) (int64, error) {
	reader := source
	if maxUploadBytes > 0 {
		reader = io.LimitReader(source, maxUploadBytes+1)
	}
	written, err := io.Copy(io.MultiWriter(file, digest), reader)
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
