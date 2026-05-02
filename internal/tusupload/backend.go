package tusupload

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tus/tusd/v2/pkg/filestore"
	tusdhandler "github.com/tus/tusd/v2/pkg/handler"

	"github.com/meigma/imgsrv/internal/intake"
)

// LocalBackend resolves completed tusd filestore uploads.
type LocalBackend struct {
	store filestore.FileStore
}

// NewLocalBackend constructs a local tusd filestore backend adapter.
func NewLocalBackend(uploadDir string) LocalBackend {
	return LocalBackend{store: filestore.New(filepath.Join(uploadDir, tusUploadSubdir))}
}

// CleanupUpload removes a local tusd filestore upload and metadata file.
func (backend LocalBackend) CleanupUpload(ctx context.Context, ref intake.UploadBackendRef) error {
	if err := ref.Validate(); err != nil {
		return err
	}
	if ref.Kind != intake.UploadBackendTus {
		return fmt.Errorf("%w: %q", intake.ErrUnsupportedBackend, ref.Kind)
	}

	upload, err := backend.store.GetUpload(ctx, ref.ID)
	if err != nil {
		if errors.Is(err, tusdhandler.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return err
	}

	return backend.store.AsTerminatableUpload(upload).Terminate(ctx)
}

// CompletedUpload returns a completed local tusd upload for a durable backend reference.
func (backend LocalBackend) CompletedUpload(
	ctx context.Context,
	ref intake.UploadBackendRef,
) (intake.CompletedUpload, error) {
	if err := ref.Validate(); err != nil {
		return intake.CompletedUpload{}, err
	}
	if ref.Kind != intake.UploadBackendTus {
		return intake.CompletedUpload{}, fmt.Errorf("%w: %q", intake.ErrUnsupportedBackend, ref.Kind)
	}

	upload, err := backend.store.GetUpload(ctx, ref.ID)
	if err != nil {
		if errors.Is(err, tusdhandler.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return intake.CompletedUpload{}, fmt.Errorf("%w: tus upload", intake.ErrNotFound)
		}

		return intake.CompletedUpload{}, err
	}
	info, err := upload.GetInfo(ctx)
	if err != nil {
		return intake.CompletedUpload{}, err
	}
	if info.IsPartial || info.SizeIsDeferred || info.Size <= 0 || info.Offset < info.Size {
		return intake.CompletedUpload{}, fmt.Errorf("%w: tus upload %q", intake.ErrUploadIncomplete, ref.ID)
	}

	path := info.Storage[filestore.StorageKeyPath]
	if path == "" {
		return intake.CompletedUpload{}, fmt.Errorf("%w: tus filestore path missing", intake.ErrInvalid)
	}
	filename := firstNonEmpty(
		info.MetaData[intake.UploadMetadataSourceFilename],
		info.MetaData[sourceFilenameMetadataKey],
		defaultSourceFilename,
	)

	return intake.CompletedUpload{
		SessionID:      intake.UploadSessionID(ref.ID),
		BackendRef:     ref,
		LocalPath:      intake.LocalUploadPath(path),
		SourceFilename: filename,
		SizeBytes:      info.Size,
	}, nil
}
