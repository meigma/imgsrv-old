package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	rootCommand := NewRootCommand(RootOptions{})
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
	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--data-dir", t.TempDir(), "--metrics-path", "metrics"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "must start with /")
}

func TestStartCommandRejectsInvalidDataDirBeforeStartingServer(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(dataDir, []byte("not a directory"), 0o600))

	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--data-dir", dataDir, "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open catalog store")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandRejectsInvalidCASDirBeforeStartingServer(t *testing.T) {
	dataDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "cas"), []byte("not a directory"), 0o600))

	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--data-dir", dataDir, "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open cas")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandRejectsNegativeMaxUploadBytesBeforeStartingServer(t *testing.T) {
	rootCommand := NewRootCommand(RootOptions{})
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

func TestStartCommandReadsCASBlobURLFromEnvironment(t *testing.T) {
	t.Setenv("IMGSRV_CAS_BLOB_URL", "unknown://bucket")

	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--data-dir", t.TempDir(), "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open cas")
	assert.Contains(t, err.Error(), "unknown://bucket")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandReadsDataDirFromEnvironment(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(dataDir, []byte("not a directory"), 0o600))
	t.Setenv("IMGSRV_DATA_DIR", dataDir)

	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open catalog store")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandRejectsUnknownCatalogStore(t *testing.T) {
	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--catalog-store", "mysql", "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), `unsupported catalog store "mysql"`)
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandRequiresRqliteURL(t *testing.T) {
	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--catalog-store", "rqlite", "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "rqlite url is required")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandRequiresPostgresURL(t *testing.T) {
	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--catalog-store", "postgres", "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "postgres url is required")
	assert.NotContains(t, err.Error(), "start api server")
}

func TestStartCommandReadsPostgresURLFromEnvironment(t *testing.T) {
	t.Setenv("IMGSRV_POSTGRES_URL", "://invalid")

	rootCommand := NewRootCommand(RootOptions{})
	rootCommand.SetArgs([]string{"start", "--catalog-store", "postgres", "--listen", "127.0.0.1:-1"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "open catalog store")
	assert.NotContains(t, err.Error(), "postgres url is required")
	assert.NotContains(t, err.Error(), "start api server")
}
