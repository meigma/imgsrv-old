package intake

import (
	"fmt"
	"strings"

	"github.com/meigma/imgsrv/internal/catalog"
)

// LocalUploadPath is a completed upload-backend-owned local filesystem path.
type LocalUploadPath string

// CompletedUpload describes a backend-completed local upload ready for shared storage acceptance.
type CompletedUpload struct {
	// SessionID identifies the imgsrv upload session this upload belongs to.
	SessionID UploadSessionID

	// BackendRef identifies the backend-owned upload object.
	BackendRef UploadBackendRef

	// LocalPath is the backend-owned completed local file.
	LocalPath LocalUploadPath

	// SourceFilename is the caller-provided filename.
	SourceFilename string

	// SizeBytes is the completed upload size in bytes.
	SizeBytes int64
}

// Validate verifies that the completed upload is complete enough to accept.
func (upload CompletedUpload) Validate() error {
	if err := upload.SessionID.Validate(); err != nil {
		return err
	}
	if err := upload.BackendRef.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(string(upload.LocalPath)) == "" {
		return fmt.Errorf("%w: completed upload local path is required", ErrInvalid)
	}
	if strings.TrimSpace(upload.SourceFilename) == "" {
		return fmt.Errorf("%w: completed upload source filename is required", ErrInvalid)
	}
	if upload.SizeBytes < 0 {
		return fmt.Errorf("%w: completed upload size bytes must be non-negative", ErrInvalid)
	}

	return nil
}

func validateCompletedUploadClaim(session UploadSession, completed CompletedUpload, jobID catalog.JobID) error {
	if err := session.Validate(); err != nil {
		return err
	}
	if session.State != UploadSessionClaiming {
		return fmt.Errorf("%w: upload session %q is not claiming", ErrConflict, session.ID)
	}
	if err := completed.Validate(); err != nil {
		return err
	}
	if completed.SessionID != session.ID {
		return fmt.Errorf("%w: completed upload session id does not match", ErrInvalid)
	}
	if completed.BackendRef != session.BackendRef {
		return fmt.Errorf("%w: completed upload backend ref does not match", ErrInvalid)
	}
	if err := jobID.Validate(); err != nil {
		return err
	}

	return nil
}
