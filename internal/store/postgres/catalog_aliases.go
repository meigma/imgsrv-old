package postgres

import (
	"context"
	"errors"
	"fmt"
	"sort"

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

func listAliasesForReleaseVersion(
	ctx context.Context,
	q queryer,
	releaseID catalog.ReleaseID,
	releaseName string,
	releaseVersionID catalog.ReleaseVersionID,
) ([]catalog.Alias, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT alias, alias_type, release_id, release_version_id
		FROM aliases
		WHERE release_id = ? AND release_version_id = ?
		ORDER BY alias
	`, releaseID, releaseVersionID)
	if err != nil {
		return nil, fmt.Errorf("list aliases: %w", err)
	}
	defer rows.Close()

	var aliases []catalog.Alias
	for rows.Next() {
		var alias catalog.Alias
		var storedName string
		if err := rows.Scan(&storedName, &alias.Type, &alias.ReleaseID, &alias.ReleaseVersionID); err != nil {
			return nil, fmt.Errorf("scan alias: %w", err)
		}
		alias.Name = materializedAliasName(releaseName, storedName)
		aliases = append(aliases, alias)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list aliases: %w", err)
	}

	return aliases, nil
}

func listProjectionAliasesForVariant(
	ctx context.Context,
	q queryer,
	releaseID catalog.ReleaseID,
	variant catalog.ImageVariant,
	materialization catalog.IncusMaterialization,
) ([]catalog.Alias, error) {
	var competingMaterializations int
	if err := q.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM incus_image_materializations
		JOIN image_variant_formats
			ON image_variant_formats.id = incus_image_materializations.image_format_id
		JOIN image_variants
			ON image_variants.id = image_variant_formats.image_variant_id
		JOIN release_versions ON release_versions.id = image_variants.release_version_id
		WHERE image_variants.release_version_id = ?
			AND incus_image_materializations.simplestreams_architecture = ?
			AND image_variant_formats.format = ?
			AND image_variants.tombstoned_at IS NULL
			AND image_variant_formats.tombstoned_at IS NULL
			AND incus_image_materializations.tombstoned_at IS NULL
			AND release_versions.tombstoned_at IS NULL
	`,
		variant.ReleaseVersionID,
		materialization.SimplestreamsArchitecture,
		catalog.ImageFormatQCOW2,
	).Scan(&competingMaterializations); err != nil {
		return nil, fmt.Errorf("count projection alias materializations: %w", err)
	}
	if competingMaterializations > 1 {
		return nil, nil
	}

	return listAliasesForReleaseVersion(ctx, q, releaseID, variant.Identity.ReleaseName, variant.ReleaseVersionID)
}

func applyAliasAssignments(
	ctx context.Context,
	tx *transaction,
	release catalog.Release,
	releaseVersionID catalog.ReleaseVersionID,
	jobID catalog.JobID,
	assignments []catalog.AliasAssignment,
	movedAt string,
) error {
	if err := lockAliasAssignments(ctx, tx, release.ID, assignments); err != nil {
		return err
	}

	for _, assignment := range assignments {
		if err := applyAliasAssignment(ctx, tx, release, releaseVersionID, jobID, assignment, movedAt); err != nil {
			return err
		}
	}

	return nil
}

func lockAliasAssignments(
	ctx context.Context,
	tx *transaction,
	releaseID catalog.ReleaseID,
	assignments []catalog.AliasAssignment,
) error {
	aliases := make([]string, 0, len(assignments))
	for _, assignment := range assignments {
		aliases = append(aliases, assignment.Name)
	}
	sort.Strings(aliases)

	for _, alias := range aliases {
		if err := lockAliasDecision(ctx, tx, releaseID, alias); err != nil {
			return err
		}
	}

	return nil
}

func lockAliasDecision(
	ctx context.Context,
	tx *transaction,
	releaseID catalog.ReleaseID,
	alias string,
) error {
	var locked bool
	err := tx.QueryRowContext(ctx, `
		SELECT TRUE FROM pg_advisory_xact_lock(hashtext(?), hashtext(?))
	`, string(releaseID), alias).Scan(&locked)
	if err != nil {
		return fmt.Errorf("lock alias %q: %w", alias, err)
	}

	return nil
}

func applyAliasAssignment(
	ctx context.Context,
	tx *transaction,
	release catalog.Release,
	releaseVersionID catalog.ReleaseVersionID,
	jobID catalog.JobID,
	assignment catalog.AliasAssignment,
	movedAt string,
) error {
	current, err := getStoredAlias(ctx, tx, release.ID, release.Name, assignment.Name)
	if errors.Is(err, catalog.ErrNotFound) {
		aliasID := aliasID(release.ID, assignment.Name)
		_, insertErr := tx.ExecContext(ctx, `
			INSERT INTO aliases (id, release_id, alias, alias_type, release_version_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, aliasID, release.ID, assignment.Name, assignment.Type, releaseVersionID, movedAt, movedAt)
		if insertErr != nil {
			return fmt.Errorf("%w: insert alias %q: %w", catalog.ErrConflict, assignment.Name, insertErr)
		}

		return insertAliasMovement(ctx, tx, assignment.MovementID, aliasID, "", releaseVersionID, jobID, movedAt)
	}
	if err != nil {
		return err
	}
	if current.Type != assignment.Type {
		return fmt.Errorf("%w: alias %q already has type %q", catalog.ErrConflict, assignment.Name, current.Type)
	}
	if current.ReleaseVersionID == releaseVersionID {
		return nil
	}
	if current.Type == catalog.AliasVersion {
		return fmt.Errorf("%w: version alias %q already targets %q",
			catalog.ErrConflict,
			assignment.Name,
			current.ReleaseVersionID,
		)
	}
	movementErr := insertAliasMovement(
		ctx,
		tx,
		assignment.MovementID,
		current.ID,
		current.ReleaseVersionID,
		releaseVersionID,
		jobID,
		movedAt,
	)
	if movementErr != nil {
		return movementErr
	}

	result, err := tx.ExecContext(ctx, `
		UPDATE aliases
		SET release_version_id = ?, updated_at = ?
		WHERE id = ? AND release_version_id <> ?
	`, releaseVersionID, movedAt, current.ID, releaseVersionID)
	if err != nil {
		return fmt.Errorf("move alias %q: %w", assignment.Name, err)
	}

	return requireAffected(result, "alias")
}

func getStoredAlias(
	ctx context.Context,
	q queryer,
	releaseID catalog.ReleaseID,
	releaseName string,
	alias string,
) (storedAlias, error) {
	var current storedAlias
	current.ReleaseName = releaseName
	err := q.QueryRowContext(ctx, `
		SELECT id, alias, alias_type, release_id, release_version_id
		FROM aliases
		WHERE release_id = ? AND alias = ?
	`, releaseID, alias).Scan(
		&current.ID,
		&current.Name,
		&current.Type,
		&current.ReleaseID,
		&current.ReleaseVersionID,
	)
	if err != nil {
		return storedAlias{}, mapNotFound(err, "alias")
	}

	return current, nil
}

func insertAliasMovement(
	ctx context.Context,
	tx *transaction,
	id string,
	aliasID string,
	fromVersionID catalog.ReleaseVersionID,
	toVersionID catalog.ReleaseVersionID,
	jobID catalog.JobID,
	movedAt string,
) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO alias_movements (
			id, alias_id, from_release_version_id, to_release_version_id, job_id, moved_at
		)
		VALUES (?, ?, ?, ?, ?, ?)
	`, id, aliasID, sqlNullableString(string(fromVersionID)), toVersionID, jobID, movedAt)
	if err != nil {
		return fmt.Errorf("%w: insert alias movement %q: %w", catalog.ErrConflict, id, err)
	}

	return nil
}

func aliasID(releaseID catalog.ReleaseID, alias string) string {
	return string(releaseID) + "/" + alias
}
