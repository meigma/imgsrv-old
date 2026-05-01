package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/meigma/imgsrv/internal/httpapi"
	sqlitestore "github.com/meigma/imgsrv/internal/store/sqlite"
	"github.com/meigma/imgsrv/internal/telemetry"
)

const (
	defaultListenAddress     = "127.0.0.1:8080"
	defaultMetricsListen     = "127.0.0.1:9464"
	defaultMetricsPath       = "/metrics"
	defaultReadHeaderTimeout = 5 * time.Second
	defaultShutdownTimeout   = 10 * time.Second
)

func newStartCommand(config *viper.Viper, version string) *cobra.Command {
	command := &cobra.Command{
		Use:   "start",
		Short: "Start the imgsrv server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			logger, err := newLogger(config, cmd.ErrOrStderr())
			if err != nil {
				return err
			}

			store, err := sqlitestore.Open(cmd.Context(), sqlitestore.Config{
				DataDir: config.GetString("data-dir"),
			})
			if err != nil {
				return fmt.Errorf("open database: %w", err)
			}

			telemetryProviders, err := telemetry.New(cmd.Context(), telemetry.Config{
				ServiceName:    "imgsrv",
				ServiceVersion: version,
				MetricsPath:    config.GetString("metrics-path"),
			})
			if err != nil {
				return closeStoreAfter(err, store)
			}

			server := &http.Server{
				Addr: config.GetString("listen"),
				Handler: httpapi.NewHandler(httpapi.HandlerOptions{
					Logger:    logger,
					Telemetry: telemetryProviders,
				}),
				ReadHeaderTimeout: defaultReadHeaderTimeout,
			}

			servers := []serverSpec{
				{
					name:   "api",
					server: server,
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

			return closeStoreAfter(runHTTPServers(cmd.Context(), telemetryProviders, servers), store)
		},
	}
	command.Flags().String("listen", defaultListenAddress, "address for the HTTP server to listen on")
	command.Flags().String("data-dir", sqlitestore.DefaultDataDir, "directory for service state, staging, and CAS data")
	command.Flags().String("metrics-listen", defaultMetricsListen, "address for the metrics HTTP server to listen on")
	command.Flags().String("metrics-path", defaultMetricsPath, "path for Prometheus metrics")

	return command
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

func closeStoreAfter(runErr error, store *sqlitestore.Store) error {
	if closeErr := store.Close(); closeErr != nil {
		return errors.Join(runErr, fmt.Errorf("close database: %w", closeErr))
	}

	return runErr
}
