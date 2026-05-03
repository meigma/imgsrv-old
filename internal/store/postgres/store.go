package postgres

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib" // register the database/sql pgx driver
)

const (
	databaseDriverName      = "pgx"
	migrationsPath          = "migrations"
	migrationDownMarker     = "-- +goose Down"
	postgresMigrationLockID = 0x696d677372765f01
)

//go:embed migrations/*.sql
var embeddedMigrations embed.FS

// Config configures the Postgres store.
type Config struct {
	// URL is the PostgreSQL connection URL.
	URL string
}

// Store owns the Postgres database connection.
type Store struct {
	db *database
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

	if err := applyMigrations(ctx, sqlDB); err != nil {
		return nil, closeAfterError(sqlDB, fmt.Errorf("apply database migrations: %w", err))
	}

	return &Store{
		db: &database{sqlDB: sqlDB},
	}, nil
}

// Close releases the Postgres database connection.
func (store *Store) Close() error {
	if store == nil || store.db == nil {
		return nil
	}

	err := store.db.Close()
	store.db = nil

	return err
}

// SchemaVersion returns the current applied schema migration version.
func (store *Store) SchemaVersion(ctx context.Context) (int64, error) {
	if store == nil || store.db == nil {
		return 0, errors.New("postgres store is not open")
	}

	var version sql.NullInt64
	err := store.db.QueryRowContext(ctx, `
		SELECT MAX(version)
		FROM imgsrv_schema_migrations
	`).Scan(&version)
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	if !version.Valid {
		return 0, nil
	}

	return version.Int64, nil
}

func configureDatabase(ctx context.Context, db *sql.DB) error {
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping postgres database: %w", err)
	}

	return nil
}

type migration struct {
	version int64
	name    string
	sql     string
}

func applyMigrations(ctx context.Context, db *sql.DB) error {
	migrations, err := postgresMigrations()
	if err != nil {
		return err
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open migration connection: %w", err)
	}
	defer func() {
		_ = conn.Close()
	}()

	if _, lockErr := conn.ExecContext(
		ctx,
		`SELECT pg_advisory_lock($1)`,
		int64(postgresMigrationLockID),
	); lockErr != nil {
		return fmt.Errorf("acquire postgres migration lock: %w", lockErr)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, int64(postgresMigrationLockID))
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin database migrations: %w", err)
	}
	if err := migrateTx(ctx, tx, migrations); err != nil {
		_ = tx.Rollback()

		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit database migrations: %w", err)
	}

	return nil
}

func migrateTx(ctx context.Context, tx *sql.Tx, migrations []migration) error {
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS imgsrv_schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		return fmt.Errorf("prepare schema migrations table: %w", err)
	}

	applied, err := appliedMigrations(ctx, tx)
	if err != nil {
		return err
	}
	for _, migration := range migrations {
		if applied[migration.version] {
			continue
		}
		if _, err := tx.ExecContext(ctx, migration.sql); err != nil {
			return fmt.Errorf("apply schema migration %d: %w", migration.version, err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO imgsrv_schema_migrations (version, name)
			VALUES ($1, $2)
		`, migration.version, migration.name); err != nil {
			return fmt.Errorf("record schema migration %d: %w", migration.version, err)
		}
	}

	return nil
}

func appliedMigrations(ctx context.Context, tx *sql.Tx) (map[int64]bool, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT version
		FROM imgsrv_schema_migrations
	`)
	if err != nil {
		return nil, fmt.Errorf("list schema migrations: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	applied := make(map[int64]bool)
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("scan schema migration: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read schema migrations: %w", err)
	}

	return applied, nil
}

func postgresMigrations() ([]migration, error) {
	migrationFS, err := fs.Sub(embeddedMigrations, migrationsPath)
	if err != nil {
		return nil, fmt.Errorf("load postgres migrations: %w", err)
	}
	entries, err := fs.ReadDir(migrationFS, ".")
	if err != nil {
		return nil, fmt.Errorf("read postgres migrations: %w", err)
	}
	sort.Slice(entries, func(i int, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	migrations := make([]migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		parsed, err := readPostgresMigration(migrationFS, entry.Name())
		if err != nil {
			return nil, err
		}
		migrations = append(migrations, parsed)
	}

	return migrations, nil
}

func readPostgresMigration(migrationFS fs.FS, name string) (migration, error) {
	versionText, _, found := strings.Cut(name, "_")
	if !found {
		return migration{}, fmt.Errorf("migration %q is missing version prefix", name)
	}
	version, err := strconv.ParseInt(versionText, 10, 64)
	if err != nil {
		return migration{}, fmt.Errorf("parse migration version %q: %w", name, err)
	}
	content, err := fs.ReadFile(migrationFS, name)
	if err != nil {
		return migration{}, fmt.Errorf("read postgres migration %q: %w", name, err)
	}

	sqlText := string(content)
	upSQL := sqlText
	if beforeDown, _, found := strings.Cut(sqlText, migrationDownMarker); found {
		upSQL = beforeDown
	}

	return migration{
		version: version,
		name:    name,
		sql:     strings.TrimSpace(upSQL),
	}, nil
}

func closeAfterError(db *sql.DB, err error) error {
	if closeErr := db.Close(); closeErr != nil {
		return errors.Join(err, fmt.Errorf("close postgres database: %w", closeErr))
	}

	return err
}
