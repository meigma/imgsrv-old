package schema

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const migrationsPath = "migrations"

//go:embed migrations/*.sql
var embeddedMigrations embed.FS

// Migration is one portable catalog schema migration.
type Migration struct {
	// Version is the numeric migration version.
	Version int64

	// Name is the descriptive migration name from the filename.
	Name string

	// Filename is the migration file name.
	Filename string

	// SQL is the full migration file content.
	SQL string

	// Statements are the parsed Up statements.
	Statements []string

	// Checksum is the sha256 checksum of SQL.
	Checksum string
}

// Migrations returns the portable catalog schema migrations in version order.
func Migrations() ([]Migration, error) {
	entries, err := fs.ReadDir(embeddedMigrations, migrationsPath)
	if err != nil {
		return nil, fmt.Errorf("read schema migrations: %w", err)
	}

	migrations := make([]Migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".sql" {
			continue
		}

		version, name, err := parseMigrationFilename(entry.Name())
		if err != nil {
			return nil, err
		}

		path := filepath.ToSlash(filepath.Join(migrationsPath, entry.Name()))
		content, err := embeddedMigrations.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read schema migration %q: %w", entry.Name(), err)
		}

		statements, err := ParseUpStatements(string(content))
		if err != nil {
			return nil, fmt.Errorf("parse schema migration %q: %w", entry.Name(), err)
		}

		sum := sha256.Sum256(content)
		migrations = append(migrations, Migration{
			Version:    version,
			Name:       name,
			Filename:   entry.Name(),
			SQL:        string(content),
			Statements: statements,
			Checksum:   hex.EncodeToString(sum[:]),
		})
	}

	sort.Slice(migrations, func(left, right int) bool {
		return migrations[left].Version < migrations[right].Version
	})

	return migrations, nil
}

// GooseFS returns the portable migrations as an [fs.FS] rooted at the migration directory.
func GooseFS() (fs.FS, error) {
	migrations, err := fs.Sub(embeddedMigrations, migrationsPath)
	if err != nil {
		return nil, fmt.Errorf("load schema migrations: %w", err)
	}

	return migrations, nil
}

// ParseUpStatements extracts executable Up statements from a goose-style SQL migration.
//
//nolint:gocognit // The annotation parser is a small state machine and is clearer kept together.
func ParseUpStatements(sql string) ([]string, error) {
	const (
		annotationPrefix = "-- +goose "
		upAnnotation     = "Up"
		downAnnotation   = "Down"
		beginAnnotation  = "StatementBegin"
		endAnnotation    = "StatementEnd"
	)

	var statements []string
	var builder strings.Builder
	inUp := false
	inStatementBlock := false

	flush := func() {
		statement := strings.TrimSpace(builder.String())
		builder.Reset()
		if statement != "" {
			statements = append(statements, statement)
		}
	}

	for line := range strings.SplitSeq(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		if annotation, ok := strings.CutPrefix(trimmed, annotationPrefix); ok {
			switch annotation {
			case upAnnotation:
				inUp = true
			case downAnnotation:
				if inStatementBlock {
					return nil, errors.New("unterminated statement block before down migration")
				}
				flush()
				return statements, nil
			case beginAnnotation:
				if !inUp {
					continue
				}
				if inStatementBlock {
					return nil, errors.New("nested statement block")
				}
				flush()
				inStatementBlock = true
			case endAnnotation:
				if !inStatementBlock {
					return nil, errors.New("statement end without statement begin")
				}
				flush()
				inStatementBlock = false
			}
			continue
		}

		if !inUp {
			continue
		}

		builder.WriteString(line)
		builder.WriteByte('\n')
		if !inStatementBlock && strings.HasSuffix(trimmed, ";") {
			flush()
		}
	}

	if inStatementBlock {
		return nil, errors.New("unterminated statement block")
	}
	flush()

	return statements, nil
}

func parseMigrationFilename(filename string) (int64, string, error) {
	stem := strings.TrimSuffix(filename, filepath.Ext(filename))
	versionText, name, ok := strings.Cut(stem, "_")
	if !ok {
		return 0, "", fmt.Errorf("invalid migration filename %q", filename)
	}

	version, err := strconv.ParseInt(versionText, 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("invalid migration version in %q: %w", filename, err)
	}

	return version, name, nil
}
