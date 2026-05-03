package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/datadir"
	"github.com/meigma/imgsrv/internal/httpapi"
	"github.com/meigma/imgsrv/internal/intake"
	postgresstore "github.com/meigma/imgsrv/internal/store/postgres"
	rqlitestore "github.com/meigma/imgsrv/internal/store/rqlite"
	sqlitestore "github.com/meigma/imgsrv/internal/store/sqlite"
	"github.com/meigma/imgsrv/internal/telemetry"
	"github.com/meigma/imgsrv/internal/tusupload"
	"github.com/meigma/imgsrv/internal/upload"
)

const (
	defaultListenAddress     = "127.0.0.1:8080"
	defaultMetricsListen     = "127.0.0.1:9464"
	defaultMetricsPath       = "/metrics"
	defaultReadHeaderTimeout = 5 * time.Second
	defaultCatalogStore      = "sqlite"
	defaultServeCAS          = true
	defaultShutdownTimeout   = 10 * time.Second
)

func newStartCommand(config *viper.Viper, version string) *cobra.Command {
	command := &cobra.Command{
		Use:   "start",
		Short: "Start the imgsrv server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runStartCommand(cmd.Context(), cmd.ErrOrStderr(), config, version)
		},
	}
	command.Flags().String("listen", defaultListenAddress, "address for the HTTP server to listen on")
	command.Flags().String("catalog-store", defaultCatalogStore, "catalog store backend: sqlite, postgres, or rqlite")
	command.Flags().
		String("data-dir", sqlitestore.DefaultDataDir, "directory for service state, upload scratch, working files, and CAS data")
	command.Flags().String("cas-blob-url", "", "Go CDK blob URL for immutable CAS storage")
	command.Flags().Int64("max-upload-bytes", 0, "maximum qcow2 upload size in bytes; 0 disables the app-level cap")
	command.Flags().String("rqlite-url", "", "base URL for the rqlite catalog store")
	command.Flags().String("rqlite-username", "", "basic auth username for the rqlite catalog store")
	command.Flags().String("rqlite-password", "", "basic auth password for the rqlite catalog store")
	command.Flags().String("postgres-url", "", "PostgreSQL connection URL for the catalog store")
	command.Flags().Bool("serve-cas", defaultServeCAS, "serve immutable CAS blobs from the HTTP server")
	command.Flags().String("metrics-listen", defaultMetricsListen, "address for the metrics HTTP server to listen on")
	command.Flags().String("metrics-path", defaultMetricsPath, "path for Prometheus metrics")

	return command
}

func runStartCommand(ctx context.Context, stderr io.Writer, config *viper.Viper, version string) error {
	logger, err := newLogger(config, stderr)
	if err != nil {
		return err
	}

	layout := datadir.New(config.GetString("data-dir"))
	store, err := openCatalogStore(ctx, config, layout.Root())
	if err != nil {
		return fmt.Errorf("open catalog store: %w", err)
	}

	casStore, err := cas.Open(ctx, configuredCAS(config, layout))
	if err != nil {
		return closeStoresAfter(fmt.Errorf("open cas: %w", err), store, nil)
	}
	if prepareErr := prepareProcessingDirs(layout); prepareErr != nil {
		return closeStoresAfter(prepareErr, store, casStore)
	}

	uploadService, err := upload.NewService(upload.Options{
		Repository: store,
	})
	if err != nil {
		return closeStoresAfter(fmt.Errorf("configure upload intake: %w", err), store, casStore)
	}
	tusUploadService, err := tusupload.NewService(tusupload.Options{
		Repository:     store,
		UploadDir:      layout.UploadDir(),
		WorkingDir:     layout.WorkingDir(),
		MaxUploadBytes: config.GetInt64("max-upload-bytes"),
		Logger:         logger,
	})
	if err != nil {
		return closeStoresAfter(fmt.Errorf("configure tus upload intake: %w", err), store, casStore)
	}

	telemetryProviders, err := telemetry.New(ctx, telemetry.Config{
		ServiceName:    "imgsrv",
		ServiceVersion: version,
		MetricsPath:    config.GetString("metrics-path"),
	})
	if err != nil {
		return closeStoresAfter(err, store, casStore)
	}

	servers := startCommandServers(config, logger, telemetryProviders, casStore, uploadService, tusUploadService)
	tusUploadService.Start(context.Background())
	runErr := runHTTPServers(ctx, telemetryProviders, servers)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
	defer cancel()
	if shutdownErr := tusUploadService.Shutdown(shutdownCtx); shutdownErr != nil {
		runErr = errors.Join(runErr, fmt.Errorf("shutdown tus upload service: %w", shutdownErr))
	}

	return closeStoresAfter(runErr, store, casStore)
}

func startCommandServers(
	config *viper.Viper,
	logger *slog.Logger,
	telemetryProviders *telemetry.Telemetry,
	casStore cas.Store,
	uploadService *upload.Service,
	tusUploadService *tusupload.Service,
) []serverSpec {
	servers := []serverSpec{
		{
			name: "api",
			server: &http.Server{
				Addr: config.GetString("listen"),
				Handler: httpapi.NewHandler(httpapi.HandlerOptions{
					Logger:             logger,
					Telemetry:          telemetryProviders,
					ServeCAS:           config.GetBool("serve-cas"),
					CASStore:           casStore,
					PublicationUploads: uploadService,
					TusUploads:         tusUploadService.Handler(),
					TusUploadPath:      tusupload.BasePath,
				}),
				ReadHeaderTimeout: defaultReadHeaderTimeout,
			},
		},
	}
	if metricsListen := config.GetString("metrics-listen"); metricsListen != "" {
		servers = append(servers, serverSpec{
			name: "metrics",
			server: &http.Server{
				Addr:              metricsListen,
				Handler:           telemetryProviders.MetricsHandler,
				ReadHeaderTimeout: defaultReadHeaderTimeout,
			},
		})
	}

	return servers
}

func prepareProcessingDirs(layout datadir.Layout) error {
	for _, dir := range []string{layout.UploadDir(), layout.WorkingDir()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("prepare processing directory %q: %w", dir, err)
		}
	}

	return nil
}

func configuredCAS(config *viper.Viper, layout datadir.Layout) cas.Config {
	if blobURL := config.GetString("cas-blob-url"); blobURL != "" {
		return cas.Config{BlobURL: blobURL}
	}

	return cas.Config{Dir: layout.CASDir()}
}

type catalogStore interface {
	catalog.Repository
	intake.Repository
	Close() error
}

func openCatalogStore(ctx context.Context, config *viper.Viper, dataDir string) (catalogStore, error) {
	switch backend := config.GetString("catalog-store"); backend {
	case "sqlite":
		return sqlitestore.Open(ctx, sqlitestore.Config{
			DataDir: dataDir,
		})
	case "rqlite":
		return rqlitestore.Open(ctx, rqlitestore.Config{
			URL:      config.GetString("rqlite-url"),
			Username: config.GetString("rqlite-username"),
			Password: config.GetString("rqlite-password"),
		})
	case "postgres":
		return postgresstore.Open(ctx, postgresstore.Config{
			URL: config.GetString("postgres-url"),
		})
	default:
		return nil, fmt.Errorf("unsupported catalog store %q", backend)
	}
}

type serverSpec struct {
	name   string
	server *http.Server
}

type serverError struct {
	name string
	err  error
}

func runHTTPServers(ctx context.Context, telemetryProviders *telemetry.Telemetry, servers []serverSpec) error {
	errChan := make(chan serverError, len(servers))
	for _, spec := range servers {
		go func(spec serverSpec) {
			err := spec.server.ListenAndServe()
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errChan <- serverError{name: spec.name, err: err}
				return
			}

			errChan <- serverError{name: spec.name}
		}(spec)
	}

	select {
	case <-ctx.Done():
		return shutdownHTTPServers(telemetryProviders, servers)
	case result := <-errChan:
		if result.err != nil {
			if err := shutdownHTTPServers(telemetryProviders, servers); err != nil {
				return fmt.Errorf("start %s server: %w; shutdown: %w", result.name, result.err, err)
			}

			return fmt.Errorf("start %s server: %w", result.name, result.err)
		}

		return shutdownHTTPServers(telemetryProviders, servers)
	}
}

func shutdownHTTPServers(telemetryProviders *telemetry.Telemetry, servers []serverSpec) error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
	defer cancel()

	for _, spec := range servers {
		if err := spec.server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown %s server: %w", spec.name, err)
		}
	}
	if err := telemetryProviders.Shutdown(shutdownCtx); err != nil {
		return err
	}

	return nil
}

func closeStoresAfter(runErr error, store catalogStore, casStore cas.Store) error {
	if casStore != nil {
		if closeErr := casStore.Close(); closeErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close cas: %w", closeErr))
		}
	}
	if store != nil {
		if closeErr := store.Close(); closeErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close database: %w", closeErr))
		}
	}

	return runErr
}
