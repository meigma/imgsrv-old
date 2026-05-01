package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // register the database/sql sqlite driver
)

const (
	// DefaultDataDir is the local development data directory used when none is configured.
	DefaultDataDir = ".imgsrv"

	databaseDriverName = "sqlite"
	databaseFileName   = "imgsrv.db"
	migrationsPath     = "migrations"
)

//go:embed migrations/*.sql
var embeddedMigrations embed.FS

// Config configures the SQLite store.
type Config struct {
	// DataDir is the service data directory containing state, staging, and CAS data.
	DataDir string
}

// Store owns the SQLite database connection and schema migration provider.
type Store struct {
	db       *sql.DB
	provider *goose.Provider
}

// Open opens the SQLite database and applies embedded schema migrations.
func Open(ctx context.Context, config Config) (*Store, error) {
	databasePath, err := databasePath(config)
	if err != nil {
		return nil, err
	}

	db, err := sql.Open(databaseDriverName, databasePath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if configureErr := configureDatabase(ctx, db); configureErr != nil {
		return nil, closeAfterError(db, configureErr)
	}

	provider, err := newMigrationProvider(db)
	if err != nil {
		return nil, closeAfterError(db, err)
	}

	if _, err := provider.Up(ctx); err != nil {
		return nil, closeAfterError(db, fmt.Errorf("apply database migrations: %w", err))
	}

	return &Store{
		db:       db,
		provider: provider,
	}, nil
}

// Close releases the SQLite database connection.
func (store *Store) Close() error {
	if store == nil || store.db == nil {
		return nil
	}

	err := store.db.Close()
	store.db = nil
	store.provider = nil

	return err
}

// SchemaVersion returns the current applied schema migration version.
func (store *Store) SchemaVersion(ctx context.Context) (int64, error) {
	if store == nil || store.provider == nil {
		return 0, errors.New("sqlite store is not open")
	}

	version, err := store.provider.GetDBVersion(ctx)
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}

	return version, nil
}

func databasePath(config Config) (string, error) {
	dataDir := config.DataDir
	if dataDir == "" {
		dataDir = DefaultDataDir
	}

	stateDir := filepath.Join(dataDir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", fmt.Errorf("prepare database directory %q: %w", stateDir, err)
	}

	return filepath.Join(stateDir, databaseFileName), nil
}

func configureDatabase(ctx context.Context, db *sql.DB) error {
	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
	}
	for _, pragma := range pragmas {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			return fmt.Errorf("configure sqlite %q: %w", pragma, err)
		}
	}

	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping sqlite database: %w", err)
	}

	return nil
}

func newMigrationProvider(db *sql.DB) (*goose.Provider, error) {
	migrations, err := fs.Sub(embeddedMigrations, migrationsPath)
	if err != nil {
		return nil, fmt.Errorf("load embedded migrations: %w", err)
	}

	provider, err := goose.NewProvider(
		goose.DialectSQLite3,
		db,
		migrations,
		goose.WithDisableGlobalRegistry(true),
		goose.WithLogger(goose.NopLogger()),
	)
	if err != nil {
		return nil, fmt.Errorf("configure database migrations: %w", err)
	}

	return provider, nil
}

func closeAfterError(db *sql.DB, err error) error {
	if closeErr := db.Close(); closeErr != nil {
		return errors.Join(err, fmt.Errorf("close sqlite database: %w", closeErr))
	}

	return err
}
