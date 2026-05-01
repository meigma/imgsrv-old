package rqlite

import (
	"encoding/json"
	"fmt"
	"time"
)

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

func sqlNullableString(value string) any {
	if value == "" {
		return nil
	}

	return value
}

func stringValue(row map[string]any, column string) (string, error) {
	value, ok := row[column]
	if !ok || value == nil {
		return "", fmt.Errorf("missing string column %q", column)
	}

	switch typed := value.(type) {
	case string:
		return typed, nil
	case json.Number:
		return typed.String(), nil
	default:
		return "", fmt.Errorf("column %q is %T, not string", column, value)
	}
}

func optionalStringValue(row map[string]any, column string) (string, error) {
	value, ok := row[column]
	if !ok || value == nil {
		return "", nil
	}

	return stringValue(row, column)
}

func intValue(row map[string]any, column string) (int, error) {
	value, err := int64Value(row, column)
	if err != nil {
		return 0, err
	}

	return int(value), nil
}

func int64Value(row map[string]any, column string) (int64, error) {
	value, ok := row[column]
	if !ok || value == nil {
		return 0, fmt.Errorf("missing integer column %q", column)
	}

	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, fmt.Errorf("parse integer column %q: %w", column, err)
		}

		return parsed, nil
	case float64:
		return int64(typed), nil
	default:
		return 0, fmt.Errorf("column %q is %T, not integer", column, value)
	}
}

func optionalTimestampValue(row map[string]any, column string) (*time.Time, error) {
	value, err := optionalStringValue(row, column)
	if err != nil || value == "" {
		return nil, err
	}

	parsed, err := parseTimestamp(value)
	if err != nil {
		return nil, err
	}

	return &parsed, nil
}
