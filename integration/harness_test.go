//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	dockercontainer "github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	containerDataDir    = "/data"
	containerListenPort = "8080/tcp"
)

type environment struct {
	BaseURL string
	DataDir string

	container testcontainers.Container
}

func newEnvironment(t *testing.T) *environment {
	t.Helper()

	ctx := context.Background()
	binaryPath := buildImgSrvBinary(t)
	env := &environment{
		DataDir: t.TempDir(),
	}
	env.reset(t)

	container, err := testcontainers.Run(
		ctx,
		"alpine:3.21",
		testcontainers.WithEntrypoint("/usr/local/bin/imgsrv"),
		testcontainers.WithCmd(
			"start",
			"--listen",
			"0.0.0.0:8080",
			"--data-dir",
			containerDataDir,
			"--metrics-listen=",
			"--log-format",
			"json",
			"--verbosity",
			"debug",
		),
		testcontainers.WithExposedPorts(containerListenPort),
		testcontainers.WithFiles(testcontainers.ContainerFile{
			HostFilePath:      binaryPath,
			ContainerFilePath: "/usr/local/bin/imgsrv",
			FileMode:          0o755,
		}),
		testcontainers.WithMounts(
			testcontainers.BindMount(
				env.DataDir,
				testcontainers.ContainerMountTarget(containerDataDir),
			),
		),
		testcontainers.WithConfigModifier(func(config *dockercontainer.Config) {
			config.User = fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
		}),
		testcontainers.WithWaitStrategy(
			wait.ForHTTP("/api/jobs/readiness").
				WithPort(containerListenPort).
				WithStatusCodeMatcher(func(status int) bool {
					return status == http.StatusNotImplemented
				}).
				WithStartupTimeout(30*time.Second),
		),
	)
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)

	t.Cleanup(func() {
		if t.Failed() {
			env.logs(t)
		}
	})

	host, err := container.Host(ctx)
	require.NoError(t, err)
	port, err := container.MappedPort(ctx, containerListenPort)
	require.NoError(t, err)

	env.container = container
	env.BaseURL = fmt.Sprintf("http://%s:%s", host, port.Port())

	return env
}

func (env *environment) reset(t *testing.T) {
	t.Helper()

	require.NoError(t, os.RemoveAll(env.DataDir))
	require.NoError(t, os.MkdirAll(env.DataDir, 0o700))
}

func (env *environment) stop(t *testing.T) {
	t.Helper()

	if env.container == nil {
		return
	}
	require.NoError(t, testcontainers.TerminateContainer(env.container))
	env.container = nil
}

func (env *environment) logs(t *testing.T) {
	t.Helper()

	if env.container == nil {
		return
	}
	logs, err := env.container.Logs(context.Background())
	if err != nil {
		t.Logf("read imgsrv container logs: %v", err)
		return
	}
	defer logs.Close()

	content, err := io.ReadAll(logs)
	if err != nil {
		t.Logf("read imgsrv container logs: %v", err)
		return
	}
	if len(bytes.TrimSpace(content)) > 0 {
		t.Logf("imgsrv container logs:\n%s", content)
	}
}

func (env *environment) client() client {
	return client{
		BaseURL: env.BaseURL,
		HTTP:    &http.Client{Timeout: 10 * time.Second},
	}
}

func (env *environment) inspector(t *testing.T) *inspector {
	t.Helper()

	return newInspector(t, env)
}

func (env *environment) hostPath(containerPath string) string {
	if containerPath == containerDataDir {
		return env.DataDir
	}

	return filepath.Join(env.DataDir, filepath.FromSlash(strings.TrimPrefix(containerPath, containerDataDir+"/")))
}

func buildImgSrvBinary(t *testing.T) string {
	t.Helper()

	repoRoot := repoRoot(t)
	binaryPath := filepath.Join(t.TempDir(), "imgsrv")
	command := exec.CommandContext(
		context.Background(),
		"go",
		"build",
		"-trimpath",
		"-o",
		binaryPath,
		"./cmd/imgsrv",
	)
	command.Dir = repoRoot
	command.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"GOOS=linux",
		"GOARCH="+runtime.GOARCH,
	)
	output, err := command.CombinedOutput()
	require.NoErrorf(t, err, "build imgsrv binary:\n%s", output)

	return binaryPath
}

func repoRoot(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)

	return filepath.Dir(filepath.Dir(file))
}
