package rqlite

import (
	"context"
	"fmt"

	"github.com/meigma/imgsrv/internal/catalog"
)

type storedAlias struct {
	ID               string
	Name             string
	Type             catalog.AliasType
	ReleaseID        catalog.ReleaseID
	ReleaseName      string
	ReleaseVersionID catalog.ReleaseVersionID
}

func (store *Store) listAliasesForReleaseVersion(
	ctx context.Context,
	releaseID catalog.ReleaseID,
	releaseName string,
	releaseVersionID catalog.ReleaseVersionID,
) ([]catalog.Alias, error) {
	rows, err := store.client.query(ctx, `
		SELECT alias, alias_type, release_id, release_version_id
		FROM aliases
		WHERE release_id = ? AND release_version_id = ?
		ORDER BY alias
	`, releaseID, releaseVersionID)
	if err != nil {
		return nil, fmt.Errorf("list aliases: %w", err)
	}

	aliases := make([]catalog.Alias, 0, len(rows))
	for _, row := range rows {
		alias, err := scanAlias(row)
		if err != nil {
			return nil, err
		}
		alias.Name = materializedAliasName(releaseName, alias.Name)
		aliases = append(aliases, alias)
	}

	return aliases, nil
}

func (store *Store) aliasAssignmentStatements(
	ctx context.Context,
	release catalog.Release,
	releaseVersionID catalog.ReleaseVersionID,
	jobID catalog.JobID,
	assignments []catalog.AliasAssignment,
	movedAt string,
) ([]statement, error) {
	statements := make([]statement, 0, len(assignments)*statementsPerAliasAssignment)
	for _, assignment := range assignments {
		assignmentStatements, err := store.aliasAssignmentStatement(
			ctx,
			release,
			releaseVersionID,
			jobID,
			assignment,
			movedAt,
		)
		if err != nil {
			return nil, err
		}
		statements = append(statements, assignmentStatements...)
	}

	return statements, nil
}

func (store *Store) aliasAssignmentStatement(
	ctx context.Context,
	release catalog.Release,
	releaseVersionID catalog.ReleaseVersionID,
	jobID catalog.JobID,
	assignment catalog.AliasAssignment,
	movedAt string,
) ([]statement, error) {
	rows, err := store.client.query(ctx, `
		SELECT id, alias, alias_type, release_id, release_version_id
		FROM aliases
		WHERE release_id = ? AND alias = ?
	`, release.ID, assignment.Name)
	if err != nil {
		return nil, fmt.Errorf("read alias %q: %w", assignment.Name, err)
	}
	if len(rows) == 0 {
		aliasID := aliasID(release.ID, assignment.Name)

		return []statement{
			sqlStatement(`
				INSERT INTO aliases (id, release_id, alias, alias_type, release_version_id, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
			`, aliasID, release.ID, assignment.Name, assignment.Type, releaseVersionID, movedAt, movedAt),
			insertAliasMovementStatement(assignment.MovementID, aliasID, "", releaseVersionID, jobID, movedAt),
		}, nil
	}

	current, err := scanStoredAlias(rows[0], release.Name)
	if err != nil {
		return nil, err
	}
	if current.Type != assignment.Type {
		return nil, fmt.Errorf("%w: alias %q already has type %q", catalog.ErrConflict, assignment.Name, current.Type)
	}
	if current.ReleaseVersionID == releaseVersionID {
		return nil, nil
	}
	if current.Type == catalog.AliasVersion {
		return nil, fmt.Errorf("%w: version alias %q already targets %q",
			catalog.ErrConflict,
			assignment.Name,
			current.ReleaseVersionID,
		)
	}

	return []statement{
		insertAliasMovementFromCurrentStatement(assignment.MovementID, current.ID, releaseVersionID, jobID, movedAt),
		sqlStatement(`
			UPDATE aliases
			SET release_version_id = ?, updated_at = ?
			WHERE id = ?
				AND release_version_id <> ?
		`, releaseVersionID, movedAt, current.ID, releaseVersionID),
	}, nil
}

func scanStoredAlias(row map[string]any, releaseName string) (storedAlias, error) {
	var alias storedAlias
	var err error

	if alias.ID, err = stringValue(row, "id"); err != nil {
		return storedAlias{}, err
	}
	if alias.Name, err = stringValue(row, "alias"); err != nil {
		return storedAlias{}, err
	}
	aliasType, err := stringValue(row, "alias_type")
	if err != nil {
		return storedAlias{}, err
	}
	alias.Type = catalog.AliasType(aliasType)
	if alias.ReleaseID, err = releaseIDValue(row, "release_id"); err != nil {
		return storedAlias{}, err
	}
	if alias.ReleaseVersionID, err = releaseVersionIDValue(row, "release_version_id"); err != nil {
		return storedAlias{}, err
	}
	alias.ReleaseName = releaseName

	return alias, nil
}

func insertAliasMovementStatement(
	id string,
	aliasID string,
	fromVersionID catalog.ReleaseVersionID,
	toVersionID catalog.ReleaseVersionID,
	jobID catalog.JobID,
	movedAt string,
) statement {
	return sqlStatement(`
		INSERT INTO alias_movements (
			id, alias_id, from_release_version_id, to_release_version_id, job_id, moved_at
		)
		VALUES (?, ?, ?, ?, ?, ?)
	`, id, aliasID, sqlNullableString(string(fromVersionID)), toVersionID, jobID, movedAt)
}

func insertAliasMovementFromCurrentStatement(
	id string,
	aliasID string,
	toVersionID catalog.ReleaseVersionID,
	jobID catalog.JobID,
	movedAt string,
) statement {
	return sqlStatement(`
		INSERT INTO alias_movements (
			id, alias_id, from_release_version_id, to_release_version_id, job_id, moved_at
		)
		SELECT ?, id, release_version_id, ?, ?, ?
		FROM aliases
		WHERE id = ?
			AND release_version_id <> ?
	`, id, toVersionID, jobID, movedAt, aliasID, toVersionID)
}

func aliasID(releaseID catalog.ReleaseID, alias string) string {
	return string(releaseID) + "/" + alias
}
