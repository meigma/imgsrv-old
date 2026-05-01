package cli

import (
	"bytes"
	"context"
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
	rootCommand.SetArgs([]string{"start", "--listen", "127.0.0.1:-1"})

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
	rootCommand.SetArgs([]string{"start", "--metrics-path", "metrics"})

	err := rootCommand.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "must start with /")
}
