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
) (catalog.ImageVariant, error) {
	if err := input.Validate(); err != nil {
		return catalog.ImageVariant{}, err
	}

	var published catalog.ImageVariant
	err := store.withTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		published, txErr = completePublicationTx(ctx, tx, input)

		return txErr
	})
	if err != nil {
		return catalog.ImageVariant{}, err
	}

	return published, nil
}

func completePublicationTx(
	ctx context.Context,
	tx *sql.Tx,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariant, error) {
	job, err := getPublicationJob(ctx, tx, input.JobID)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	if validateErr := validatePublicationJobForCompletion(job, input); validateErr != nil {
		return catalog.ImageVariant{}, validateErr
	}
	releaseErr := ensureRelease(ctx, tx, input.Release, input.CompletedAt)
	if releaseErr != nil {
		return catalog.ImageVariant{}, releaseErr
	}
	versionErr := ensureReleaseVersion(ctx, tx, input.ReleaseVersion, input.CompletedAt)
	if versionErr != nil {
		return catalog.ImageVariant{}, versionErr
	}

	existing, err := getImageVariantByIdentityTx(ctx, tx, input.Variant.Identity)
	if err == nil {
		return completeExistingPublication(ctx, tx, existing, input)
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return catalog.ImageVariant{}, err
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
	if job.Identity != input.Variant.Identity {
		return fmt.Errorf("%w: publication job identity does not match variant identity", catalog.ErrConflict)
	}
	if job.ImageVariantID != "" && job.ImageVariantID != input.Variant.ID {
		return fmt.Errorf("%w: publication job already references image variant %q",
			catalog.ErrConflict,
			job.ImageVariantID,
		)
	}

	return nil
}

func completeExistingPublication(
	ctx context.Context,
	tx *sql.Tx,
	existing catalog.ImageVariant,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariant, error) {
	if existing.TombstonedAt != nil {
		return catalog.ImageVariant{}, fmt.Errorf("%w: image variant identity is tombstoned", catalog.ErrConflict)
	}
	if !samePublishedContent(existing, input) {
		return catalog.ImageVariant{}, fmt.Errorf(
			"%w: image variant identity already exists with different content",
			catalog.ErrConflict,
		)
	}
	if err := applyAliasAssignments(
		ctx,
		tx,
		input.Release,
		input.ReleaseVersion.ID,
		input.JobID,
		input.Aliases,
		formatTimestamp(input.CompletedAt),
	); err != nil {
		return catalog.ImageVariant{}, err
	}
	if err := markJobPublished(ctx, tx, input.JobID, existing.ID, input.CompletedAt); err != nil {
		return catalog.ImageVariant{}, err
	}

	return getImageVariant(ctx, tx, "image_variants.id = ?", existing.ID)
}

func insertNewPublication(
	ctx context.Context,
	tx *sql.Tx,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariant, error) {
	if err := insertCASBlobs(ctx, tx, input.Artifacts, input.CompletedAt); err != nil {
		return catalog.ImageVariant{}, err
	}
	if err := insertPublishedImageVariant(ctx, tx, input); err != nil {
		return catalog.ImageVariant{}, err
	}
	if err := insertImageArtifacts(ctx, tx, input.Variant.ID, input.Artifacts); err != nil {
		return catalog.ImageVariant{}, err
	}
	if err := applyAliasAssignments(
		ctx,
		tx,
		input.Release,
		input.ReleaseVersion.ID,
		input.JobID,
		input.Aliases,
		formatTimestamp(input.CompletedAt),
	); err != nil {
		return catalog.ImageVariant{}, err
	}
	if err := markJobPublished(ctx, tx, input.JobID, input.Variant.ID, input.CompletedAt); err != nil {
		return catalog.ImageVariant{}, err
	}

	return getImageVariant(ctx, tx, "image_variants.id = ?", input.Variant.ID)
}

func ensureRelease(ctx context.Context, tx *sql.Tx, release catalog.Release, createdAt time.Time) error {
	var existing catalog.Release
	var title sql.NullString
	var description sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT id, name, title, description
		FROM releases
		WHERE name = ?
	`, release.Name).Scan(&existing.ID, &existing.Name, &title, &description)
	if err == nil {
		existing.Title = emptyWhenNull(title)
		existing.Description = emptyWhenNull(description)
		if existing.ID != release.ID ||
			existing.Title != release.Title ||
			existing.Description != release.Description {
			return fmt.Errorf("%w: release %q already exists with different metadata",
				catalog.ErrConflict,
				release.Name,
			)
		}

		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read release %q: %w", release.Name, err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO releases (id, name, title, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		release.ID,
		release.Name,
		sqlNullableString(release.Title),
		sqlNullableString(release.Description),
		formatTimestamp(createdAt),
		formatTimestamp(createdAt),
	)
	if err != nil {
		return fmt.Errorf("%w: insert release %q: %w", catalog.ErrConflict, release.Name, err)
	}

	return nil
}

func ensureReleaseVersion(
	ctx context.Context,
	tx *sql.Tx,
	version catalog.ReleaseVersion,
	publishedAt time.Time,
) error {
	var existingID catalog.ReleaseVersionID
	var tombstonedAt sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT id, tombstoned_at
		FROM release_versions
		WHERE release_id = ? AND version = ?
	`, version.ReleaseID, version.Version).Scan(&existingID, &tombstonedAt)
	if err == nil {
		if existingID != version.ID {
			return fmt.Errorf("%w: release version %q already exists with different id",
				catalog.ErrConflict,
				version.Version,
			)
		}
		if tombstonedAt.Valid {
			return fmt.Errorf("%w: release version %q is tombstoned", catalog.ErrConflict, version.Version)
		}

		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read release version %q: %w", version.Version, err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO release_versions (
			id, release_id, version, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		version.ID,
		version.ReleaseID,
		version.Version,
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
	)
	if err != nil {
		return fmt.Errorf("%w: insert release version %q: %w", catalog.ErrConflict, version.Version, err)
	}

	return nil
}

func getImageVariantByIdentityTx(
	ctx context.Context,
	tx *sql.Tx,
	identity catalog.VariantIdentity,
) (catalog.ImageVariant, error) {
	return getImageVariant(ctx, tx, `
		releases.name = ?
		AND release_versions.version = ?
		AND image_variants.os = ?
		AND image_variants.architecture = ?
		AND image_variants.variant = ?
	`,
		identity.ReleaseName,
		identity.Version,
		identity.OS,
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

func insertPublishedImageVariant(ctx context.Context, tx *sql.Tx, input catalog.CompletePublicationInput) error {
	variant := input.Variant
	_, err := tx.ExecContext(ctx, `
		INSERT INTO image_variants (
			id, release_version_id, os, os_release, architecture, simplestreams_architecture,
			variant, description, image_type, simplestreams_serial, simplestreams_product_key,
			incus_fingerprint, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		variant.ID,
		variant.ReleaseVersionID,
		variant.Identity.OS,
		sqlNullableString(variant.OSRelease),
		variant.Identity.Architecture,
		variant.SimplestreamsArchitecture,
		variant.Identity.Variant,
		sqlNullableString(variant.Description),
		variant.ImageType,
		variant.SimplestreamsSerial,
		variant.SimplestreamsProductKey,
		variant.IncusFingerprint,
		formatTimestamp(input.CompletedAt),
		formatTimestamp(input.CompletedAt),
		formatTimestamp(input.CompletedAt),
	)
	if err != nil {
		return fmt.Errorf("%w: insert image variant: %w", catalog.ErrConflict, err)
	}

	return nil
}

func insertImageArtifacts(
	ctx context.Context,
	tx *sql.Tx,
	variantID catalog.ImageVariantID,
	artifacts []catalog.ImageArtifact,
) error {
	for _, artifact := range artifacts {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO image_variant_artifacts (
				image_variant_id, artifact_type, blob_algorithm, blob_digest, source_sha256,
				simplestreams_item_name, simplestreams_ftype
			)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`,
			variantID,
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
	variantID catalog.ImageVariantID,
	completedAt time.Time,
) error {
	result, err := tx.ExecContext(ctx, `
		UPDATE publication_jobs
		SET
			state = ?,
			progress_percent = 100,
			image_variant_id = ?,
			failure_message = NULL,
			updated_at = ?,
			finished_at = ?
		WHERE id = ?
	`,
		catalog.JobPublished,
		variantID,
		formatTimestamp(completedAt),
		formatTimestamp(completedAt),
		jobID,
	)
	if err != nil {
		return fmt.Errorf("mark publication job published: %w", err)
	}

	return requireAffected(result, "publication job")
}

func samePublishedContent(existing catalog.ImageVariant, input catalog.CompletePublicationInput) bool {
	return samePublishedVariantMetadata(existing, input.Variant) &&
		samePublishedArtifactMetadata(existing.Artifacts, input.Artifacts)
}

func samePublishedVariantMetadata(existing catalog.ImageVariant, requested catalog.ImageVariant) bool {
	return existing.ReleaseVersionID == requested.ReleaseVersionID &&
		existing.Identity == requested.Identity &&
		existing.SimplestreamsArchitecture == requested.SimplestreamsArchitecture &&
		existing.OSRelease == requested.OSRelease &&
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
