package tusupload

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tus/tusd/v2/pkg/filestore"
	tusdhandler "github.com/tus/tusd/v2/pkg/handler"

	"github.com/meigma/imgsrv/internal/intake"
)

func TestLocalBackendReturnsCompletedUpload(t *testing.T) {
	uploadRoot := t.TempDir()
	tusDir := filepath.Join(uploadRoot, tusUploadSubdir)
	require.NoError(t, os.MkdirAll(tusDir, 0o700))
	store := filestore.New(tusDir)
	upload, err := store.NewUpload(context.Background(), tusdhandler.FileInfo{
		ID:   "upl_tus",
		Size: int64(len("qcow2 bytes")),
		MetaData: tusdhandler.MetaData{
			intake.UploadMetadataSourceFilename: "../disk.qcow2",
		},
	})
	require.NoError(t, err)
	written, err := upload.WriteChunk(context.Background(), 0, strings.NewReader("qcow2 bytes"))
	require.NoError(t, err)
	assert.Equal(t, int64(len("qcow2 bytes")), written)

	backend := NewLocalBackend(uploadRoot)
	completed, err := backend.CompletedUpload(context.Background(), intake.UploadBackendRef{
		Kind: intake.UploadBackendTus,
		ID:   "upl_tus",
	})

	require.NoError(t, err)
	assert.Equal(t, intake.UploadSessionID("upl_tus"), completed.SessionID)
	assert.Equal(t, "../disk.qcow2", completed.SourceFilename)
	assert.Equal(t, int64(len("qcow2 bytes")), completed.SizeBytes)
	assert.True(t, filepath.IsAbs(string(completed.LocalPath)))
}

func TestLocalBackendReportsIncompleteUpload(t *testing.T) {
	uploadRoot := t.TempDir()
	tusDir := filepath.Join(uploadRoot, tusUploadSubdir)
	require.NoError(t, os.MkdirAll(tusDir, 0o700))
	store := filestore.New(tusDir)
	_, err := store.NewUpload(context.Background(), tusdhandler.FileInfo{
		ID:   "upl_incomplete",
		Size: 10,
	})
	require.NoError(t, err)

	backend := NewLocalBackend(uploadRoot)
	_, err = backend.CompletedUpload(context.Background(), intake.UploadBackendRef{
		Kind: intake.UploadBackendTus,
		ID:   "upl_incomplete",
	})

	require.Error(t, err)
	require.ErrorIs(t, err, intake.ErrUploadIncomplete)
}

func TestLocalBackendCleansUpload(t *testing.T) {
	uploadRoot := t.TempDir()
	tusDir := filepath.Join(uploadRoot, tusUploadSubdir)
	require.NoError(t, os.MkdirAll(tusDir, 0o700))
	store := filestore.New(tusDir)
	upload, err := store.NewUpload(context.Background(), tusdhandler.FileInfo{
		ID:   "upl_cleanup",
		Size: int64(len("qcow2 bytes")),
	})
	require.NoError(t, err)
	_, err = upload.WriteChunk(context.Background(), 0, strings.NewReader("qcow2 bytes"))
	require.NoError(t, err)

	backend := NewLocalBackend(uploadRoot)
	err = backend.CleanupUpload(context.Background(), intake.UploadBackendRef{
		Kind: intake.UploadBackendTus,
		ID:   "upl_cleanup",
	})

	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(tusDir, "upl_cleanup"))
	assert.NoFileExists(t, filepath.Join(tusDir, "upl_cleanup.info"))
}
