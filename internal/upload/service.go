package upload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

const (
	generatedIDBytes         = 16
	generatedSessionIDPrefix = "upl_"
	defaultSessionTTL        = 24 * time.Hour
)

var (
	// ErrInvalidInput reports a malformed or unsupported upload request.
	ErrInvalidInput = errors.New("upload: invalid input")

	// ErrTooLarge reports that a configured upload size limit was exceeded.
	ErrTooLarge = errors.New("upload: too large")
)

// Repository persists durable upload sessions.
type Repository interface {
	intake.Repository
}

// NewUploadSessionIDFunc returns a new service-owned upload session ID.
type NewUploadSessionIDFunc func() (intake.UploadSessionID, error)

// NowFunc returns the current time for catalog records.
type NowFunc func() time.Time

// Options configures the upload session service.
type Options struct {
	// Repository persists durable upload-session intent.
	Repository Repository

	// NewUploadSessionID returns a fresh upload session ID. Nil selects a random ID generator.
	NewUploadSessionID NewUploadSessionIDFunc

	// Now returns the current time. Nil selects time.Now.
	Now NowFunc

	// UploadSessionTTL controls when unfinished upload sessions can be abandoned.
	UploadSessionTTL time.Duration
}

// Service creates and looks up durable upload sessions.
type Service struct {
	repository   Repository
	newSessionID NewUploadSessionIDFunc
	now          NowFunc
	sessionTTL   time.Duration
}

// CreateInput describes publisher metadata for a resumable upload session.
type CreateInput struct {
	// ReleaseName is the publisher-facing release name.
	ReleaseName string

	// Version is the publisher-facing release version.
	Version string

	// OS is the publisher-facing operating system dimension.
	OS string

	// Architecture is the publisher-facing architecture value.
	Architecture string

	// Variant is the publisher-facing image variant.
	Variant string

	// Format is the expected image format. Empty defaults to qcow2 for v1.
	Format catalog.ImageFormat

	// PublishMetadataJSON is the original structured publish metadata.
	PublishMetadataJSON string
}

// CreatedSession describes an upload session waiting for tus bytes.
type CreatedSession struct {
	// Session is the durable upload session.
	Session intake.UploadSession
}

// SessionStatus describes durable upload-session status.
type SessionStatus struct {
	// Session is the durable upload session.
	Session intake.UploadSession
}

// NewService constructs an upload session service.
func NewService(options Options) (*Service, error) {
	if options.Repository == nil {
		return nil, fmt.Errorf("%w: repository is required", ErrInvalidInput)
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
		repository:   options.Repository,
		newSessionID: newSessionID,
		now:          now,
		sessionTTL:   sessionTTL,
	}, nil
}

// Create records publication intent for a tus upload session.
func (service *Service) Create(ctx context.Context, input CreateInput) (CreatedSession, error) {
	if err := input.prepareAndValidate(); err != nil {
		return CreatedSession{}, err
	}
	sessionID, err := service.newSessionID()
	if err != nil {
		return CreatedSession{}, fmt.Errorf("generate upload session id: %w", err)
	}
	if validateErr := sessionID.Validate(); validateErr != nil {
		return CreatedSession{}, validateErr
	}

	createdAt := service.now().UTC()
	session, err := service.repository.CreateUploadSession(ctx, intake.CreateUploadSessionInput{
		ID: sessionID,
		BackendRef: intake.UploadBackendRef{
			Kind: intake.UploadBackendTus,
			ID:   string(sessionID),
		},
		Intent: intake.PublicationIntent{
			Identity: catalog.VariantIdentity{
				ReleaseName:  input.ReleaseName,
				Version:      input.Version,
				OS:           input.OS,
				Architecture: input.Architecture,
				Variant:      input.Variant,
			},
			Format:              input.Format,
			PublishMetadataJSON: input.PublishMetadataJSON,
		},
		ExpiresAt: createdAt.Add(service.sessionTTL),
		CreatedAt: createdAt,
	})
	if err != nil {
		return CreatedSession{}, err
	}

	return CreatedSession{Session: session}, nil
}

// Get returns durable upload-session status.
func (service *Service) Get(ctx context.Context, id intake.UploadSessionID) (SessionStatus, error) {
	session, err := service.repository.GetUploadSession(ctx, id)
	if err != nil {
		return SessionStatus{}, err
	}

	return SessionStatus{Session: session}, nil
}

func (input *CreateInput) prepareAndValidate() error {
	if strings.TrimSpace(input.PublishMetadataJSON) == "" {
		return fmt.Errorf("%w: publish metadata json is required", ErrInvalidInput)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(input.PublishMetadataJSON), &raw); err != nil {
		return fmt.Errorf("%w: decode metadata json: %w", ErrInvalidInput, err)
	}
	identity := catalog.VariantIdentity{
		ReleaseName:  input.ReleaseName,
		Version:      input.Version,
		OS:           input.OS,
		Architecture: input.Architecture,
		Variant:      input.Variant,
	}
	if err := identity.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	if input.Format == "" {
		input.Format = catalog.ImageFormatQCOW2
	}
	if err := input.Format.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}

	return nil
}

func randomUploadSessionID() (intake.UploadSessionID, error) {
	var randomBytes [generatedIDBytes]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return "", err
	}

	return intake.UploadSessionID(generatedSessionIDPrefix + hex.EncodeToString(randomBytes[:])), nil
}
