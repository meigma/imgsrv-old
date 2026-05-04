package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

func TestVersionCommandPrintsConfiguredVersion(t *testing.T) {
	stdout := new(bytes.Buffer)
	rootCommand := NewRootCommand(RootOptions{
		Version: "v1.2.3",
		Stdout:  stdout,
	})
	rootCommand.SetArgs([]string{"version"})

	err := rootCommand.ExecuteContext(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "v1.2.3\n", stdout.String())
}

func TestVersionCommandDefaultsToDev(t *testing.T) {
	stdout := new(bytes.Buffer)
	rootCommand := NewRootCommand(RootOptions{
		Stdout: stdout,
	})
	rootCommand.SetArgs([]string{"version"})

	err := rootCommand.ExecuteContext(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "dev\n", stdout.String())
}

func TestStartCommandRejectsInvalidListenAddress(t *testing.T) {
	rootCommand := newRootCommandWithFakeCatalogStore()
	rootCommand.SetArgs([]string{"start", "--data-dir", t.TempDir(), "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "start api server")
}

func TestStartCommandRejectsInvalidLogFormatFlag(t *testing.T) {
	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"--log-format", "xml", "start"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid log-format")
}

func TestStartCommandReadsVerbosityFromEnvironment(t *testing.T) {
	t.Setenv("IMGSRV_VERBOSITY", "loud")
	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid verbosity")
}

func TestStartCommandRejectsInvalidMetricsPathFlag(t *testing.T) {
	rootCommand := newRootCommandWithFakeCatalogStore()
	rootCommand.SetArgs([]string{"start", "--data-dir", t.TempDir(), "--metrics-path", "metrics"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "must start with /")
}

func TestStartCommandRejectsInvalidDataDirBeforeStartingServer(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(dataDir, []byte("not a directory"), 0o600))

	rootCommand := newRootCommandWithFakeCatalogStore()
	rootCommand.SetArgs([]string{"start", "--data-dir", dataDir, "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open storage")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandRejectsInvalidPublishedStorageDirBeforeStartingServer(t *testing.T) {
	storageDir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(storageDir, []byte("not a directory"), 0o600))

	rootCommand := newRootCommandWithFakeCatalogStore()
	rootCommand.SetArgs([]string{
		"start",
		"--data-dir", t.TempDir(),
		"--storage-dir", storageDir,
		"--listen", "127.0.0.1:-1",
	})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open storage")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandReadsStorageDirFromEnvironment(t *testing.T) {
	storageDir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(storageDir, []byte("not a directory"), 0o600))
	t.Setenv("IMGSRV_STORAGE_DIR", storageDir)

	rootCommand := newRootCommandWithFakeCatalogStore()
	rootCommand.SetArgs([]string{"start", "--data-dir", t.TempDir(), "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open storage")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandRejectsNegativeMaxUploadBytesBeforeStartingServer(t *testing.T) {
	rootCommand := newRootCommandWithFakeCatalogStore()
	rootCommand.SetArgs([]string{
		"start",
		"--data-dir", t.TempDir(),
		"--listen", "127.0.0.1:-1",
		"--max-upload-bytes", "-1",
	})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "configure tus upload intake")
	assert.Contains(t, err.Error(), "max upload bytes must be non-negative")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandReadsDataDirFromEnvironment(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(dataDir, []byte("not a directory"), 0o600))
	t.Setenv("IMGSRV_DATA_DIR", dataDir)

	rootCommand := newRootCommandWithFakeCatalogStore()
	rootCommand.SetArgs([]string{"start", "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open storage")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandRequiresPostgresURL(t *testing.T) {
	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "postgres url is required")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandReadsPostgresURLFromEnvironment(t *testing.T) {
	t.Setenv("IMGSRV_POSTGRES_URL", "://invalid")

	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open catalog store")
	assert.NotContains(t, err.Error(), "postgres url is required")
	assert.NotContains(t, err.Error(), "start api server")
}

func newRootCommandWithFakeCatalogStore() *cobra.Command {
	return NewRootCommand(RootOptions{
		openCatalogStore: func(context.Context, *viper.Viper) (catalogStore, error) {
			return fakeStartCatalogStore{}, nil
		},
	})
}

type fakeStartCatalogStore struct {
	fakeStartCatalogRepository
	fakeStartIntakeRepository
}

func (fakeStartCatalogStore) Close() error {
	return nil
}

func (fakeStartCatalogStore) ListReconcilableUploadSessions(
	context.Context,
	time.Time,
) ([]intake.UploadSession, error) {
	return nil, nil
}

type fakeStartCatalogRepository interface {
	catalog.Repository
}

type fakeStartIntakeRepository interface {
	intake.Repository
}
