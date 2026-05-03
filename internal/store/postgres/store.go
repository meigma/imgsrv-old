package postgres

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	_ "github.com/jackc/pgx/v5/stdlib" // register the database/sql pgx driver
	"github.com/pressly/goose/v3"
	gooselock "github.com/pressly/goose/v3/lock"
)

const (
	databaseDriverName                  = "pgx"
	migrationsPath                      = "migrations"
	postgresMigrationLockID             = 0x696d677372765f01
	postgresMigrationLockRetrySeconds   = 1
	postgresMigrationLockRetryCount     = 300
	postgresMigrationUnlockRetrySeconds = 1
	postgresMigrationUnlockRetryCount   = 60
)

//go:embed migrations/*.sql
var embeddedMigrations embed.FS

// Config configures the Postgres store.
type Config struct {
	// URL is the PostgreSQL connection URL.
	URL string
}

// Store owns the Postgres database connection and schema migration provider.
type Store struct {
	db       *database
	provider *goose.Provider
}

// Open opens the Postgres database and applies embedded schema migrations.
func Open(ctx context.Context, config Config) (*Store, error) {
	if config.URL == "" {
		return nil, errors.New("postgres url is required")
	}

	sqlDB, err := sql.Open(databaseDriverName, config.URL)
	if err != nil {
		return nil, fmt.Errorf("open postgres database: %w", err)
	}

	if configureErr := configureDatabase(ctx, sqlDB); configureErr != nil {
		return nil, closeAfterError(sqlDB, configureErr)
	}

	provider, err := newMigrationProvider(sqlDB)
	if err != nil {
		return nil, closeAfterError(sqlDB, err)
	}

	if _, err := provider.Up(ctx); err != nil {
		return nil, closeAfterError(sqlDB, fmt.Errorf("apply database migrations: %w", err))
	}

	return &Store{
		db:       &database{sqlDB: sqlDB},
		provider: provider,
	}, nil
}

// Close releases the Postgres database connection.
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
		return 0, errors.New("postgres store is not open")
	}

	version, err := store.provider.GetDBVersion(ctx)
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}

	return version, nil
}

func configureDatabase(ctx context.Context, db *sql.DB) error {
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping postgres database: %w", err)
	}

	return nil
}

func newMigrationProvider(db *sql.DB) (*goose.Provider, error) {
	migrations, err := postgresMigrationFS()
	if err != nil {
		return nil, err
	}
	locker, err := postgresMigrationLocker()
	if err != nil {
		return nil, err
	}

	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		db,
		migrations,
		goose.WithDisableGlobalRegistry(true),
		goose.WithLogger(goose.NopLogger()),
		goose.WithSessionLocker(locker),
	)
	if err != nil {
		return nil, fmt.Errorf("configure database migrations: %w", err)
	}

	return provider, nil
}

func postgresMigrationLocker() (gooselock.SessionLocker, error) {
	locker, err := gooselock.NewPostgresSessionLocker(
		gooselock.WithLockID(postgresMigrationLockID),
		gooselock.WithLockTimeout(postgresMigrationLockRetrySeconds, postgresMigrationLockRetryCount),
		gooselock.WithUnlockTimeout(postgresMigrationUnlockRetrySeconds, postgresMigrationUnlockRetryCount),
	)
	if err != nil {
		return nil, fmt.Errorf("configure postgres migration lock: %w", err)
	}

	return locker, nil
}

func postgresMigrationFS() (fs.FS, error) {
	migrations, err := fs.Sub(embeddedMigrations, migrationsPath)
	if err != nil {
		return nil, fmt.Errorf("load postgres migrations: %w", err)
	}

	return migrations, nil
}

func closeAfterError(db *sql.DB, err error) error {
	if closeErr := db.Close(); closeErr != nil {
		return errors.Join(err, fmt.Errorf("close postgres database: %w", closeErr))
	}

	return err
}
