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
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcnetwork "github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	containerDataDir    = "/data"
	containerStorageDir = "/storage"
	containerListenPort = "8080/tcp"
)

type environment struct {
	BaseURL          string
	DataDir          string
	StorageDir       string
	PostgresURL      string
	appContainerArgs []string
	appCustomizers   []testcontainers.ContainerCustomizer

	container testcontainers.Container
}

type environmentOption func(*environment)

func newEnvironment(t *testing.T, options ...environmentOption) *environment {
	t.Helper()

	ctx := context.Background()
	binaryPath := buildImgSrvBinary(t)
	env := &environment{
		DataDir:    t.TempDir(),
		StorageDir: t.TempDir(),
	}
	for _, option := range options {
		option(env)
	}
	env.reset(t)

	cmd := []string{
		"start",
		"--listen",
		"0.0.0.0:8080",
		"--data-dir",
		containerDataDir,
		"--storage-dir",
		containerStorageDir,
		"--metrics-listen=",
		"--log-format",
		"json",
		"--verbosity",
		"debug",
	}
	cmd = append(cmd, env.appContainerArgs...)

	containerOptions := []testcontainers.ContainerCustomizer{
		testcontainers.WithEntrypoint("/usr/local/bin/imgsrv"),
		testcontainers.WithCmd(cmd...),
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
			testcontainers.BindMount(
				env.StorageDir,
				testcontainers.ContainerMountTarget(containerStorageDir),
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
				WithStartupTimeout(30 * time.Second),
		),
	}
	containerOptions = append(containerOptions, env.appCustomizers...)

	container, err := testcontainers.Run(ctx, "alpine:3.21", containerOptions...)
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

func newPostgresEnvironment(t *testing.T) *environment {
	t.Helper()

	const (
		postgresAlias    = "postgres"
		postgresDatabase = "imgsrv"
		postgresUser     = "imgsrv"
		postgresPassword = "imgsrv"
	)

	ctx := context.Background()
	network, err := tcnetwork.New(ctx)
	require.NoError(t, err)
	testcontainers.CleanupNetwork(t, network)

	container, err := tcpostgres.Run(
		ctx,
		"postgres:16-alpine",
		tcpostgres.WithDatabase(postgresDatabase),
		tcpostgres.WithUsername(postgresUser),
		tcpostgres.WithPassword(postgresPassword),
		tcpostgres.BasicWaitStrategies(),
		tcnetwork.WithNetwork([]string{postgresAlias}, network),
	)
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)

	hostURL, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	appURL := fmt.Sprintf(
		"postgres://%s:%s@%s:5432/%s?sslmode=disable",
		postgresUser,
		postgresPassword,
		postgresAlias,
		postgresDatabase,
	)

	return newEnvironment(t, func(env *environment) {
		env.PostgresURL = hostURL
		env.appContainerArgs = []string{
			"--postgres-url",
			appURL,
		}
		env.appCustomizers = []testcontainers.ContainerCustomizer{
			tcnetwork.WithNetwork(nil, network),
		}
	})
}

func (env *environment) reset(t *testing.T) {
	t.Helper()

	require.NoError(t, os.RemoveAll(env.DataDir))
	require.NoError(t, os.MkdirAll(env.DataDir, 0o700))
	require.NoError(t, os.RemoveAll(env.StorageDir))
	require.NoError(t, os.MkdirAll(env.StorageDir, 0o700))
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
	if containerPath == containerStorageDir {
		return env.StorageDir
	}
	if strings.HasPrefix(containerPath, containerStorageDir+"/") {
		return filepath.Join(
			env.StorageDir,
			filepath.FromSlash(strings.TrimPrefix(containerPath, containerStorageDir+"/")),
		)
	}

	return filepath.Join(env.DataDir, filepath.FromSlash(strings.TrimPrefix(containerPath, containerDataDir+"/")))
}

func (env *environment) hostStoragePath(key string) string {
	return filepath.Join(env.StorageDir, filepath.FromSlash(key))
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
