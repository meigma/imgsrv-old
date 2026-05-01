package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/meigma/imgsrv/internal/catalog"
)

func listAliasesForImage(ctx context.Context, q queryer, imageID catalog.ImageID) ([]catalog.Alias, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT alias, alias_type, image_version_id
		FROM aliases
		WHERE image_version_id = ?
		ORDER BY alias
	`, imageID)
	if err != nil {
		return nil, fmt.Errorf("list image aliases: %w", err)
	}
	defer rows.Close()

	var aliases []catalog.Alias
	for rows.Next() {
		alias, err := scanAlias(rows)
		if err != nil {
			return nil, err
		}
		aliases = append(aliases, alias)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list image aliases: %w", err)
	}

	return aliases, nil
}

func scanAlias(scanner rowScanner) (catalog.Alias, error) {
	var alias catalog.Alias
	if err := scanner.Scan(&alias.Name, &alias.Type, &alias.ImageID); err != nil {
		return catalog.Alias{}, fmt.Errorf("scan alias: %w", err)
	}

	return alias, nil
}

func applyAliasAssignments(
	ctx context.Context,
	tx *sql.Tx,
	imageID catalog.ImageID,
	jobID catalog.JobID,
	assignments []catalog.AliasAssignment,
	movedAt string,
) error {
	for _, assignment := range assignments {
		if err := applyAliasAssignment(ctx, tx, imageID, jobID, assignment, movedAt); err != nil {
			return err
		}
	}

	return nil
}

func applyAliasAssignment(
	ctx context.Context,
	tx *sql.Tx,
	imageID catalog.ImageID,
	jobID catalog.JobID,
	assignment catalog.AliasAssignment,
	movedAt string,
) error {
	var current catalog.Alias
	err := tx.QueryRowContext(ctx, `
		SELECT alias, alias_type, image_version_id
		FROM aliases
		WHERE alias = ?
	`, assignment.Name).Scan(&current.Name, &current.Type, &current.ImageID)
	if errors.Is(err, sql.ErrNoRows) {
		_, execErr := tx.ExecContext(ctx, `
			INSERT INTO aliases (alias, alias_type, image_version_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?)
		`, assignment.Name, assignment.Type, imageID, movedAt, movedAt)
		if execErr != nil {
			return fmt.Errorf("%w: insert alias %q: %w", catalog.ErrConflict, assignment.Name, execErr)
		}

		return insertAliasMovement(ctx, tx, assignment.MovementID, assignment.Name, "", imageID, jobID, movedAt)
	}
	if err != nil {
		return fmt.Errorf("read alias %q: %w", assignment.Name, err)
	}

	if current.Type != assignment.Type {
		return fmt.Errorf("%w: alias %q already has type %q", catalog.ErrConflict, assignment.Name, current.Type)
	}
	if current.ImageID == imageID {
		return nil
	}
	if current.Type == catalog.AliasVersion {
		return fmt.Errorf("%w: version alias %q already targets %q",
			catalog.ErrConflict,
			assignment.Name,
			current.ImageID,
		)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE aliases
		SET image_version_id = ?, updated_at = ?
		WHERE alias = ?
	`, imageID, movedAt, assignment.Name); err != nil {
		return fmt.Errorf("move alias %q: %w", assignment.Name, err)
	}

	return insertAliasMovement(
		ctx,
		tx,
		assignment.MovementID,
		assignment.Name,
		current.ImageID,
		imageID,
		jobID,
		movedAt,
	)
}

func insertAliasMovement(
	ctx context.Context,
	tx *sql.Tx,
	id string,
	alias string,
	fromImageID catalog.ImageID,
	toImageID catalog.ImageID,
	jobID catalog.JobID,
	movedAt string,
) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO alias_movements (
			id, alias, from_image_version_id, to_image_version_id, job_id, moved_at
		)
		VALUES (?, ?, ?, ?, ?, ?)
	`, id, alias, sqlNullableString(string(fromImageID)), toImageID, jobID, movedAt)
	if err != nil {
		return fmt.Errorf("%w: insert alias movement %q: %w", catalog.ErrConflict, alias, err)
	}

	return nil
}
