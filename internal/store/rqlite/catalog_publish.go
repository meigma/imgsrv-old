package rqlite

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const statementsPerAliasAssignment = 2

// CompletePublication commits verified publication work into visible catalog state.
func (store *Store) CompletePublication(
	ctx context.Context,
	input catalog.CompletePublicationInput,
) (catalog.ImageVersion, error) {
	if err := input.Validate(); err != nil {
		return catalog.ImageVersion{}, err
	}

	job, err := store.getPublicationJob(ctx, input.JobID)
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	if validateErr := validatePublicationJobForCompletion(job, input); validateErr != nil {
		return catalog.ImageVersion{}, validateErr
	}

	existing, err := store.GetImageVersionByIdentity(ctx, input.Image.Identity)
	if err == nil {
		return store.completeExistingPublication(ctx, existing, input)
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return catalog.ImageVersion{}, err
	}

	return store.insertNewPublication(ctx, input)
}

func validatePublicationJobForCompletion(
	job catalog.PublicationJob,
	input catalog.CompletePublicationInput,
) error {
	if job.State == catalog.JobFailed {
		return fmt.Errorf("%w: publication job %q already failed", catalog.ErrConflict, input.JobID)
	}
	if job.State == catalog.JobPublished {
		return fmt.Errorf("%w: publication job %q already published", catalog.ErrConflict, input.JobID)
	}
	if job.Identity != input.Image.Identity {
		return fmt.Errorf("%w: publication job identity does not match image identity", catalog.ErrConflict)
	}
	if job.ImageID != "" && job.ImageID != input.Image.ID {
		return fmt.Errorf("%w: publication job already references image %q", catalog.ErrConflict, job.ImageID)
	}

	return nil
}

func (store *Store) completeExistingPublication(
	ctx context.Context,
	existing catalog.ImageVersion,
	input catalog.CompletePublicationInput,
) (catalog.ImageVersion, error) {
	if existing.TombstonedAt != nil {
		return catalog.ImageVersion{}, fmt.Errorf("%w: image identity is tombstoned", catalog.ErrConflict)
	}
	if !samePublishedContent(existing, input) {
		return catalog.ImageVersion{}, fmt.Errorf(
			"%w: image identity already exists with different content",
			catalog.ErrConflict,
		)
	}

	statements, err := store.aliasAssignmentStatements(
		ctx,
		existing.ID,
		input.JobID,
		input.Aliases,
		formatTimestamp(input.CompletedAt),
	)
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	statements = append(
		statements,
		markJobPublishedStatement(input.JobID, existing.ID, input.Image.Identity, input.CompletedAt),
	)

	results, err := store.client.execute(ctx, true, statements)
	if err != nil {
		return catalog.ImageVersion{}, mapRqliteConflict(err, "complete existing publication")
	}
	if err := store.requirePublicationCompleted(ctx, results[len(results)-1], input.JobID); err != nil {
		return catalog.ImageVersion{}, err
	}

	return store.GetImageVersion(ctx, existing.ID)
}

func (store *Store) insertNewPublication(
	ctx context.Context,
	input catalog.CompletePublicationInput,
) (catalog.ImageVersion, error) {
	statements, err := store.insertCASBlobStatements(ctx, input.Artifacts, input.CompletedAt)
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	statements = append(statements, insertPublishedImageVersionStatement(input))
	statements = append(statements, insertImageArtifactStatements(input.Image.ID, input.Artifacts)...)

	aliasStatements, err := store.aliasAssignmentStatements(
		ctx,
		input.Image.ID,
		input.JobID,
		input.Aliases,
		formatTimestamp(input.CompletedAt),
	)
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	statements = append(statements, aliasStatements...)
	statements = append(
		statements,
		markJobPublishedStatement(input.JobID, input.Image.ID, input.Image.Identity, input.CompletedAt),
	)

	results, err := store.client.execute(ctx, true, statements)
	if err != nil {
		return catalog.ImageVersion{}, mapRqliteConflict(err, "complete new publication")
	}
	if err := store.requirePublicationCompleted(ctx, results[len(results)-1], input.JobID); err != nil {
		return catalog.ImageVersion{}, err
	}

	return store.GetImageVersion(ctx, input.Image.ID)
}

func (store *Store) insertCASBlobStatements(
	ctx context.Context,
	artifacts []catalog.ImageArtifact,
	createdAt time.Time,
) ([]statement, error) {
	statements := make([]statement, 0, len(artifacts))
	for _, artifact := range artifacts {
		insertStatement, ok, insertErr := store.insertCASBlobStatement(ctx, artifact, createdAt)
		if insertErr != nil {
			return nil, insertErr
		}
		if ok {
			statements = append(statements, insertStatement)
		}
	}

	return statements, nil
}

func (store *Store) insertCASBlobStatement(
	ctx context.Context,
	artifact catalog.ImageArtifact,
	createdAt time.Time,
) (statement, bool, error) {
	rows, err := store.client.query(ctx, `
		SELECT size_bytes, cas_path
		FROM cas_blobs
		WHERE algorithm = ? AND digest = ?
	`, cas.AlgorithmSHA256, artifact.BlobDigest.String())
	if err != nil {
		return statement{}, false, fmt.Errorf("read cas blob %q: %w", artifact.BlobDigest, err)
	}
	if len(rows) > 0 {
		size, err := int64Value(rows[0], "size_bytes")
		if err != nil {
			return statement{}, false, err
		}
		path, err := stringValue(rows[0], "cas_path")
		if err != nil {
			return statement{}, false, err
		}
		if size != artifact.SizeBytes || path != artifact.CASPath {
			return statement{}, false, fmt.Errorf("%w: cas blob %q already has different metadata",
				catalog.ErrConflict,
				artifact.BlobDigest,
			)
		}

		return statement{}, false, nil
	}

	return sqlStatement(`
		INSERT INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
		VALUES (?, ?, ?, ?, ?)
	`,
		cas.AlgorithmSHA256,
		artifact.BlobDigest.String(),
		artifact.SizeBytes,
		artifact.CASPath,
		formatTimestamp(createdAt),
	), true, nil
}

func insertPublishedImageVersionStatement(input catalog.CompletePublicationInput) statement {
	image := input.Image

	return sqlStatement(`
		INSERT INTO image_versions (
			id, name, version, architecture, simplestreams_architecture, variant,
			os, release, release_title, description, image_type, simplestreams_serial,
			simplestreams_product_key, incus_fingerprint, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		image.ID,
		image.Identity.Name,
		image.Identity.Version,
		image.Identity.Architecture,
		image.SimplestreamsArchitecture,
		image.Identity.Variant,
		sqlNullableString(image.OS),
		sqlNullableString(image.Release),
		sqlNullableString(image.ReleaseTitle),
		sqlNullableString(image.Description),
		image.ImageType,
		image.SimplestreamsSerial,
		image.SimplestreamsProductKey,
		image.IncusFingerprint,
		formatTimestamp(input.CompletedAt),
		formatTimestamp(input.CompletedAt),
		formatTimestamp(input.CompletedAt),
	)
}

func insertImageArtifactStatements(
	imageID catalog.ImageID,
	artifacts []catalog.ImageArtifact,
) []statement {
	statements := make([]statement, 0, len(artifacts))
	for _, artifact := range artifacts {
		statements = append(statements, sqlStatement(`
			INSERT INTO image_artifacts (
				image_version_id, artifact_type, blob_algorithm, blob_digest, source_sha256,
				simplestreams_item_name, simplestreams_ftype
			)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`,
			imageID,
			artifact.Type,
			cas.AlgorithmSHA256,
			artifact.BlobDigest.String(),
			artifact.SourceSHA256.String(),
			artifact.SimplestreamsItemName,
			artifact.SimplestreamsFType,
		))
	}

	return statements
}

func (store *Store) aliasAssignmentStatements(
	ctx context.Context,
	imageID catalog.ImageID,
	jobID catalog.JobID,
	assignments []catalog.AliasAssignment,
	movedAt string,
) ([]statement, error) {
	statements := make([]statement, 0, len(assignments)*statementsPerAliasAssignment)
	for _, assignment := range assignments {
		assignmentStatements, err := store.aliasAssignmentStatement(ctx, imageID, jobID, assignment, movedAt)
		if err != nil {
			return nil, err
		}
		statements = append(statements, assignmentStatements...)
	}

	return statements, nil
}

func (store *Store) aliasAssignmentStatement(
	ctx context.Context,
	imageID catalog.ImageID,
	jobID catalog.JobID,
	assignment catalog.AliasAssignment,
	movedAt string,
) ([]statement, error) {
	rows, err := store.client.query(ctx, `
		SELECT alias, alias_type, image_version_id
		FROM aliases
		WHERE alias = ?
	`, assignment.Name)
	if err != nil {
		return nil, fmt.Errorf("read alias %q: %w", assignment.Name, err)
	}
	if len(rows) == 0 {
		return []statement{
			sqlStatement(`
				INSERT INTO aliases (alias, alias_type, image_version_id, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?)
			`, assignment.Name, assignment.Type, imageID, movedAt, movedAt),
			insertAliasMovementStatement(assignment.MovementID, assignment.Name, "", imageID, jobID, movedAt),
		}, nil
	}

	current, err := scanAlias(rows[0])
	if err != nil {
		return nil, err
	}
	if current.Type != assignment.Type {
		return nil, fmt.Errorf("%w: alias %q already has type %q", catalog.ErrConflict, assignment.Name, current.Type)
	}
	if current.ImageID == imageID {
		return nil, nil
	}
	if current.Type == catalog.AliasVersion {
		return nil, fmt.Errorf("%w: version alias %q already targets %q",
			catalog.ErrConflict,
			assignment.Name,
			current.ImageID,
		)
	}

	return []statement{
		insertAliasMovementFromCurrentStatement(assignment.MovementID, assignment.Name, imageID, jobID, movedAt),
		sqlStatement(`
			UPDATE aliases
			SET image_version_id = ?, updated_at = ?
			WHERE alias = ?
				AND image_version_id <> ?
		`, imageID, movedAt, assignment.Name, imageID),
	}, nil
}

func insertAliasMovementStatement(
	id string,
	alias string,
	fromImageID catalog.ImageID,
	toImageID catalog.ImageID,
	jobID catalog.JobID,
	movedAt string,
) statement {
	return sqlStatement(`
		INSERT INTO alias_movements (
			id, alias, from_image_version_id, to_image_version_id, job_id, moved_at
		)
		VALUES (?, ?, ?, ?, ?, ?)
	`, id, alias, sqlNullableString(string(fromImageID)), toImageID, jobID, movedAt)
}

func insertAliasMovementFromCurrentStatement(
	id string,
	alias string,
	toImageID catalog.ImageID,
	jobID catalog.JobID,
	movedAt string,
) statement {
	return sqlStatement(`
		INSERT INTO alias_movements (
			id, alias, from_image_version_id, to_image_version_id, job_id, moved_at
		)
		SELECT ?, alias, image_version_id, ?, ?, ?
		FROM aliases
		WHERE alias = ?
			AND image_version_id <> ?
	`, id, toImageID, jobID, movedAt, alias, toImageID)
}

func markJobPublishedStatement(
	jobID catalog.JobID,
	imageID catalog.ImageID,
	identity catalog.Identity,
	completedAt time.Time,
) statement {
	return sqlStatement(`
		UPDATE publication_jobs
		SET
			state = ?,
			progress_percent = 100,
			image_version_id = ?,
			failure_message = NULL,
				updated_at = ?,
				finished_at = ?
		WHERE id = ?
			AND name = ?
			AND version = ?
			AND architecture = ?
			AND variant = ?
			AND (image_version_id IS NULL OR image_version_id = ?)
	`,
		catalog.JobPublished,
		imageID,
		formatTimestamp(completedAt),
		formatTimestamp(completedAt),
		jobID,
		identity.Name,
		identity.Version,
		identity.Architecture,
		identity.Variant,
		imageID,
	)
}

func (store *Store) requirePublicationCompleted(ctx context.Context, result result, jobID catalog.JobID) error {
	affected, err := resultRowsAffected(result)
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}

	job, err := store.GetPublicationJob(ctx, jobID)
	if err != nil {
		return err
	}
	if publicationJobTerminal(job.State) {
		return fmt.Errorf("%w: publication job %q is already terminal", catalog.ErrConflict, jobID)
	}

	return fmt.Errorf("%w: publication job %q preconditions changed", catalog.ErrConflict, jobID)
}

func samePublishedContent(existing catalog.ImageVersion, input catalog.CompletePublicationInput) bool {
	return samePublishedImageMetadata(existing, input.Image) &&
		samePublishedArtifactMetadata(existing.Artifacts, input.Artifacts)
}

func samePublishedImageMetadata(existing catalog.ImageVersion, requested catalog.ImageVersion) bool {
	return existing.Identity == requested.Identity &&
		existing.SimplestreamsArchitecture == requested.SimplestreamsArchitecture &&
		existing.OS == requested.OS &&
		existing.Release == requested.Release &&
		existing.ReleaseTitle == requested.ReleaseTitle &&
		existing.Description == requested.Description &&
		existing.ImageType == requested.ImageType &&
		existing.SimplestreamsSerial == requested.SimplestreamsSerial &&
		existing.SimplestreamsProductKey == requested.SimplestreamsProductKey &&
		existing.IncusFingerprint == requested.IncusFingerprint
}

func samePublishedArtifactMetadata(existing []catalog.ImageArtifact, requested []catalog.ImageArtifact) bool {
	if len(existing) != len(requested) {
		return false
	}

	existingByType := make(map[catalog.ArtifactType]catalog.ImageArtifact, len(existing))
	for _, artifact := range existing {
		existingByType[artifact.Type] = artifact
	}
	for _, artifact := range requested {
		existingArtifact, ok := existingByType[artifact.Type]
		if !ok || !sameArtifactMetadata(existingArtifact, artifact) {
			return false
		}
	}

	return true
}

func sameArtifactMetadata(existing catalog.ImageArtifact, requested catalog.ImageArtifact) bool {
	return existing.Type == requested.Type &&
		existing.BlobDigest == requested.BlobDigest &&
		existing.SourceSHA256 == requested.SourceSHA256 &&
		existing.SizeBytes == requested.SizeBytes &&
		existing.CASPath == requested.CASPath &&
		existing.SimplestreamsItemName == requested.SimplestreamsItemName &&
		existing.SimplestreamsFType == requested.SimplestreamsFType
}
