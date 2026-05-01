package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

// CompletePublication commits verified publication work into visible catalog state.
func (store *Store) CompletePublication(
	ctx context.Context,
	input catalog.CompletePublicationInput,
) (catalog.ImageVersion, error) {
	if err := input.Validate(); err != nil {
		return catalog.ImageVersion{}, err
	}

	var published catalog.ImageVersion
	err := store.withTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		published, txErr = completePublicationTx(ctx, tx, input)

		return txErr
	})
	if err != nil {
		return catalog.ImageVersion{}, err
	}

	return published, nil
}

func completePublicationTx(
	ctx context.Context,
	tx *sql.Tx,
	input catalog.CompletePublicationInput,
) (catalog.ImageVersion, error) {
	job, err := getPublicationJob(ctx, tx, input.JobID)
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	if validateErr := validatePublicationJobForCompletion(job, input); validateErr != nil {
		return catalog.ImageVersion{}, validateErr
	}

	existing, err := getImageVersionByIdentityTx(ctx, tx, input.Image.Identity)
	if err == nil {
		return completeExistingPublication(ctx, tx, existing, input)
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return catalog.ImageVersion{}, err
	}

	return insertNewPublication(ctx, tx, input)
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

func completeExistingPublication(
	ctx context.Context,
	tx *sql.Tx,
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
	if err := applyAliasAssignments(
		ctx,
		tx,
		existing.ID,
		input.JobID,
		input.Aliases,
		formatTimestamp(input.CompletedAt),
	); err != nil {
		return catalog.ImageVersion{}, err
	}
	if err := markJobPublished(ctx, tx, input.JobID, existing.ID, input.CompletedAt); err != nil {
		return catalog.ImageVersion{}, err
	}

	return getImageVersion(ctx, tx, "image_versions.id = ?", existing.ID)
}

func insertNewPublication(
	ctx context.Context,
	tx *sql.Tx,
	input catalog.CompletePublicationInput,
) (catalog.ImageVersion, error) {
	if err := insertCASBlobs(ctx, tx, input.Artifacts, input.CompletedAt); err != nil {
		return catalog.ImageVersion{}, err
	}
	if err := insertPublishedImageVersion(ctx, tx, input); err != nil {
		return catalog.ImageVersion{}, err
	}
	if err := insertImageArtifacts(ctx, tx, input.Image.ID, input.Artifacts); err != nil {
		return catalog.ImageVersion{}, err
	}
	if err := applyAliasAssignments(
		ctx,
		tx,
		input.Image.ID,
		input.JobID,
		input.Aliases,
		formatTimestamp(input.CompletedAt),
	); err != nil {
		return catalog.ImageVersion{}, err
	}
	if err := markJobPublished(ctx, tx, input.JobID, input.Image.ID, input.CompletedAt); err != nil {
		return catalog.ImageVersion{}, err
	}

	return getImageVersion(ctx, tx, "image_versions.id = ?", input.Image.ID)
}

func getImageVersionByIdentityTx(
	ctx context.Context,
	tx *sql.Tx,
	identity catalog.Identity,
) (catalog.ImageVersion, error) {
	return getImageVersion(ctx, tx, `
		image_versions.name = ?
		AND image_versions.version = ?
		AND image_versions.architecture = ?
		AND image_versions.variant = ?
	`,
		identity.Name,
		identity.Version,
		identity.Architecture,
		identity.Variant,
	)
}

func insertCASBlobs(
	ctx context.Context,
	tx *sql.Tx,
	artifacts []catalog.ImageArtifact,
	createdAt time.Time,
) error {
	for _, artifact := range artifacts {
		if err := insertCatalogCASBlob(ctx, tx, artifact, createdAt); err != nil {
			return err
		}
	}

	return nil
}

func insertCatalogCASBlob(ctx context.Context, tx *sql.Tx, artifact catalog.ImageArtifact, createdAt time.Time) error {
	var size int64
	var path string
	err := tx.QueryRowContext(ctx, `
		SELECT size_bytes, cas_path
		FROM cas_blobs
		WHERE algorithm = ? AND digest = ?
	`, cas.AlgorithmSHA256, artifact.BlobDigest.String()).Scan(&size, &path)
	if err == nil {
		if size != artifact.SizeBytes || path != artifact.CASPath {
			return fmt.Errorf("%w: cas blob %q already has different metadata",
				catalog.ErrConflict,
				artifact.BlobDigest,
			)
		}

		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read cas blob %q: %w", artifact.BlobDigest, err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
		VALUES (?, ?, ?, ?, ?)
	`,
		cas.AlgorithmSHA256,
		artifact.BlobDigest.String(),
		artifact.SizeBytes,
		artifact.CASPath,
		formatTimestamp(createdAt),
	)
	if err != nil {
		return fmt.Errorf("%w: insert cas blob %q: %w", catalog.ErrConflict, artifact.BlobDigest, err)
	}

	return nil
}

func insertPublishedImageVersion(ctx context.Context, tx *sql.Tx, input catalog.CompletePublicationInput) error {
	image := input.Image
	_, err := tx.ExecContext(ctx, `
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
	if err != nil {
		return fmt.Errorf("%w: insert image version: %w", catalog.ErrConflict, err)
	}

	return nil
}

func insertImageArtifacts(
	ctx context.Context,
	tx *sql.Tx,
	imageID catalog.ImageID,
	artifacts []catalog.ImageArtifact,
) error {
	for _, artifact := range artifacts {
		_, err := tx.ExecContext(ctx, `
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
		)
		if err != nil {
			return fmt.Errorf("%w: insert image artifact %q: %w", catalog.ErrConflict, artifact.Type, err)
		}
	}

	return nil
}

func markJobPublished(
	ctx context.Context,
	tx *sql.Tx,
	jobID catalog.JobID,
	imageID catalog.ImageID,
	completedAt time.Time,
) error {
	result, err := tx.ExecContext(ctx, `
		UPDATE publication_jobs
		SET
			state = ?,
			progress_percent = 100,
			image_version_id = ?,
			failure_message = NULL,
			updated_at = ?,
			finished_at = ?
		WHERE id = ?
	`,
		catalog.JobPublished,
		imageID,
		formatTimestamp(completedAt),
		formatTimestamp(completedAt),
		jobID,
	)
	if err != nil {
		return fmt.Errorf("mark publication job published: %w", err)
	}

	return requireAffected(result, "publication job")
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
