package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/meigma/imgsrv/internal/catalog"
)

type rowScanner interface {
	Scan(dest ...any) error
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type database struct {
	sqlDB *sql.DB
}

func (db *database) BeginTx(ctx context.Context, options *sql.TxOptions) (*transaction, error) {
	tx, err := db.sqlDB.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}

	return &transaction{sqlTx: tx}, nil
}

func (db *database) Close() error {
	return db.sqlDB.Close()
}

func (db *database) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return db.sqlDB.ExecContext(ctx, rebind(query), args...)
}

func (db *database) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return db.sqlDB.QueryContext(ctx, rebind(query), args...)
}

func (db *database) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return db.sqlDB.QueryRowContext(ctx, rebind(query), args...)
}

type transaction struct {
	sqlTx *sql.Tx
}

func (tx *transaction) Commit() error {
	return tx.sqlTx.Commit()
}

func (tx *transaction) Rollback() error {
	return tx.sqlTx.Rollback()
}

func (tx *transaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.sqlTx.ExecContext(ctx, rebind(query), args...)
}

func (tx *transaction) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return tx.sqlTx.QueryContext(ctx, rebind(query), args...)
}

func (tx *transaction) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return tx.sqlTx.QueryRowContext(ctx, rebind(query), args...)
}

const timestampLayout = "2006-01-02T15:04:05.000000000Z"

func formatTimestamp(value time.Time) string {
	return value.UTC().Format(timestampLayout)
}

func formatOptionalTimestamp(value *time.Time) any {
	if value == nil {
		return nil
	}

	return formatTimestamp(*value)
}

func parseTimestamp(value string) (time.Time, error) {
	parsed, err := time.Parse(timestampLayout, value)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339Nano, value)
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("parse timestamp %q: %w", value, err)
	}

	return parsed, nil
}

func parseOptionalTimestamp(value sql.NullString) (time.Time, bool, error) {
	if !value.Valid {
		return time.Time{}, false, nil
	}

	parsed, err := parseTimestamp(value.String)
	if err != nil {
		return time.Time{}, false, err
	}

	return parsed, true, nil
}

func sqlNullableString(value string) any {
	if value == "" {
		return nil
	}

	return value
}

func emptyWhenNull(value sql.NullString) string {
	if !value.Valid {
		return ""
	}

	return value.String
}

func rebind(query string) string {
	var builder strings.Builder
	builder.Grow(len(query))

	placeholder := 1
	for _, char := range query {
		if char != '?' {
			builder.WriteRune(char)
			continue
		}

		builder.WriteByte('$')
		builder.WriteString(strconv.Itoa(placeholder))
		placeholder++
	}

	return builder.String()
}

func mapNotFound(err error, resource string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", catalog.ErrNotFound, resource)
	}

	return err
}

func activePublicationConflict(err error) bool {
	return postgresConstraintName(err) == "jobs_active_key_unique_idx"
}

func postgresConstraintName(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}

	return ""
}
