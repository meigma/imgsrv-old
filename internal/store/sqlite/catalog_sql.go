package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
)

type rowScanner interface {
	Scan(dest ...any) error
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const timestampLayout = time.RFC3339Nano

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

func mapNotFound(err error, resource string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", catalog.ErrNotFound, resource)
	}

	return err
}
