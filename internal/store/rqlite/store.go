package rqlite

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
	"github.com/meigma/imgsrv/internal/store/schema"
)

const migrationTableName = "imgsrv_schema_migrations"

// Config configures the rqlite catalog store.
type Config struct {
	// URL is the base HTTP URL for an rqlite node.
	URL string

	// Username is the optional rqlite basic-auth username.
	Username string

	// Password is the optional rqlite basic-auth password.
	Password string

	// HTTPClient is the optional client used for rqlite HTTP requests.
	HTTPClient *http.Client
}

// Store persists catalog state in rqlite.
type Store struct {
	client *client
}

var _ catalog.Repository = (*Store)(nil)
var _ intake.Repository = (*Store)(nil)

// Open connects to rqlite and applies portable catalog migrations.
func Open(ctx context.Context, config Config) (*Store, error) {
	client, err := newClient(config)
	if err != nil {
		return nil, err
	}

	store := &Store{client: client}
	if err := store.ensureForeignKeys(ctx); err != nil {
		return nil, err
	}
	if err := store.applyMigrations(ctx); err != nil {
		return nil, err
	}

	return store, nil
}

// Close releases rqlite store resources.
func (store *Store) Close() error {
	return nil
}

// SchemaVersion returns the highest applied portable schema migration version.
func (store *Store) SchemaVersion(ctx context.Context) (int64, error) {
	if err := store.ensureMigrationTable(ctx); err != nil {
		return 0, err
	}

	rows, err := store.client.query(ctx, `
		SELECT COALESCE(MAX(version), 0) AS version
		FROM `+migrationTableName+`
	`)
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}

	return int64Value(rows[0], "version")
}

func (store *Store) ensureForeignKeys(ctx context.Context) error {
	rows, err := store.client.query(ctx, `PRAGMA foreign_keys`)
	if err != nil {
		return fmt.Errorf("read rqlite foreign key setting: %w", err)
	}
	if len(rows) == 0 {
		return errors.New("rqlite foreign key setting was not returned")
	}

	enabled, err := int64Value(rows[0], "foreign_keys")
	if err != nil {
		return err
	}
	if enabled != 1 {
		return errors.New("rqlite foreign keys must be enabled with -fk")
	}

	return nil
}

func (store *Store) applyMigrations(ctx context.Context) error {
	if err := store.ensureMigrationTable(ctx); err != nil {
		return err
	}

	applied, err := store.appliedMigrations(ctx)
	if err != nil {
		return err
	}

	migrations, err := schema.Migrations()
	if err != nil {
		return err
	}

	for _, migration := range migrations {
		checksum, ok := applied[migration.Version]
		if ok {
			if checksum != migration.Checksum {
				return fmt.Errorf("schema migration %d checksum drift", migration.Version)
			}
			continue
		}

		if err := store.applyMigration(ctx, migration); err != nil {
			return err
		}
	}

	return nil
}

func (store *Store) applyMigration(ctx context.Context, migration schema.Migration) error {
	statements := make([]statement, 0, len(migration.Statements)+1)
	for _, migrationStatement := range migration.Statements {
		statements = append(statements, sqlStatement(migrationStatement))
	}
	statements = append(statements, sqlStatement(`
		INSERT INTO `+migrationTableName+` (version, name, checksum, applied_at)
		VALUES (?, ?, ?, ?)
	`, migration.Version, migration.Name, migration.Checksum, formatTimestamp(time.Now())))

	if _, err := store.client.execute(ctx, true, statements); err != nil {
		applied, appliedErr := store.migrationApplied(ctx, migration)
		if appliedErr != nil {
			return fmt.Errorf("apply rqlite schema migration %d: %w",
				migration.Version,
				errors.Join(err, appliedErr),
			)
		}
		if applied {
			return nil
		}

		return fmt.Errorf("apply rqlite schema migration %d: %w", migration.Version, err)
	}

	return nil
}

func (store *Store) ensureMigrationTable(ctx context.Context) error {
	_, err := store.client.execute(ctx, false, []statement{sqlStatement(`
		CREATE TABLE IF NOT EXISTS ` + migrationTableName + ` (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			checksum TEXT NOT NULL,
			applied_at TEXT NOT NULL
		)
	`)})
	if err != nil {
		return fmt.Errorf("prepare rqlite schema migrations table: %w", err)
	}

	return nil
}

func (store *Store) appliedMigrations(ctx context.Context) (map[int64]string, error) {
	rows, err := store.client.query(ctx, `
		SELECT version, checksum
		FROM `+migrationTableName+`
		ORDER BY version
	`)
	if err != nil {
		return nil, fmt.Errorf("list applied rqlite schema migrations: %w", err)
	}

	applied := make(map[int64]string, len(rows))
	for _, row := range rows {
		version, err := int64Value(row, "version")
		if err != nil {
			return nil, err
		}
		checksum, err := stringValue(row, "checksum")
		if err != nil {
			return nil, err
		}
		applied[version] = checksum
	}

	return applied, nil
}

func (store *Store) migrationApplied(ctx context.Context, migration schema.Migration) (bool, error) {
	rows, err := store.client.query(ctx, `
		SELECT checksum
		FROM `+migrationTableName+`
		WHERE version = ?
	`, migration.Version)
	if err != nil {
		return false, fmt.Errorf("read rqlite schema migration %d: %w", migration.Version, err)
	}
	if len(rows) == 0 {
		return false, nil
	}

	checksum, err := stringValue(rows[0], "checksum")
	if err != nil {
		return false, err
	}
	if checksum != migration.Checksum {
		return false, fmt.Errorf("schema migration %d checksum drift", migration.Version)
	}

	return true, nil
}

func mapRqliteConflict(err error, message string) error {
	if err == nil {
		return nil
	}

	var statementErr statementError
	if errors.As(err, &statementErr) && isConflictStatementError(statementErr.message) {
		return fmt.Errorf("%w: %s: %w", catalog.ErrConflict, message, err)
	}

	return err
}

func isConflictStatementError(message string) bool {
	normalized := strings.ToUpper(message)

	return strings.Contains(normalized, "UNIQUE") ||
		strings.Contains(normalized, "CONSTRAINT FAILED") ||
		strings.Contains(normalized, "TERMINAL PUBLICATION_JOBS CANNOT CHANGE") ||
		strings.Contains(normalized, "IMMUTABLE") ||
		strings.Contains(normalized, "CANNOT CHANGE") ||
		strings.Contains(normalized, "TOMBSTONED")
}
