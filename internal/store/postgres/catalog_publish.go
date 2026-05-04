package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/storage"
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
	err := store.withTx(ctx, func(tx *transaction) error {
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
	tx *transaction,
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
	if job.Kind != catalog.JobKindPublication {
		return fmt.Errorf("%w: job %q is not a publication job", catalog.ErrConflict, input.JobID)
	}
	if job.State == catalog.JobFailed {
		return fmt.Errorf("%w: publication job %q already failed", catalog.ErrConflict, input.JobID)
	}
	if job.State == catalog.JobSucceeded {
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
	if job.Format != input.Format.Format {
		return fmt.Errorf("%w: publication job format does not match image format", catalog.ErrConflict)
	}
	if job.ImageFormatID != "" && job.ImageFormatID != input.Format.ID {
		return fmt.Errorf("%w: publication job already references image format %q",
			catalog.ErrConflict,
			job.ImageFormatID,
		)
	}

	return nil
}

func completeExistingPublication(
	ctx context.Context,
	tx *transaction,
	existing catalog.ImageVariant,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariant, error) {
	if existing.TombstonedAt != nil {
		return catalog.ImageVariant{}, fmt.Errorf("%w: image variant identity is tombstoned", catalog.ErrConflict)
	}
	if !samePublishedVariantMetadata(existing, input.Variant) {
		return catalog.ImageVariant{}, fmt.Errorf(
			"%w: image variant identity already exists with different metadata",
			catalog.ErrConflict,
		)
	}
	publishedFormat, err := ensureExistingPublicationFormat(ctx, tx, existing, input)
	if err != nil {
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
	if err := completePublicationJob(
		ctx,
		tx,
		input.JobID,
		existing.ID,
		publishedFormat.ID,
		input.CompletedAt,
	); err != nil {
		return catalog.ImageVariant{}, err
	}

	return getImageVariant(ctx, tx, "image_variants.id = ?", existing.ID)
}

func insertNewPublication(
	ctx context.Context,
	tx *transaction,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariant, error) {
	if err := insertPublicationCASBlobs(ctx, tx, input, input.CompletedAt); err != nil {
		return catalog.ImageVariant{}, err
	}
	if err := insertPublishedImageVariant(ctx, tx, input); err != nil {
		return catalog.ImageVariant{}, err
	}
	if err := insertImageVariantFormat(ctx, tx, input.Format, input.CompletedAt); err != nil {
		return catalog.ImageVariant{}, err
	}
	if input.IncusMaterialization != nil {
		if err := insertIncusMaterialization(ctx, tx, *input.IncusMaterialization, input.CompletedAt); err != nil {
			return catalog.ImageVariant{}, err
		}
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
	if err := completePublicationJob(
		ctx,
		tx,
		input.JobID,
		input.Variant.ID,
		input.Format.ID,
		input.CompletedAt,
	); err != nil {
		return catalog.ImageVariant{}, err
	}

	return getImageVariant(ctx, tx, "image_variants.id = ?", input.Variant.ID)
}

func ensureExistingPublicationFormat(
	ctx context.Context,
	tx *transaction,
	existing catalog.ImageVariant,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariantFormat, error) {
	publishedFormat, ok := findImageVariantFormat(existing.Formats, input.Format.Format)
	if !ok {
		return insertMissingPublicationFormat(ctx, tx, input)
	}

	if publishedFormat.TombstonedAt != nil {
		return catalog.ImageVariantFormat{}, fmt.Errorf("%w: image format %q is tombstoned",
			catalog.ErrConflict,
			publishedFormat.Format,
		)
	}
	if !samePublishedFormatMetadata(publishedFormat, input.Format) {
		return catalog.ImageVariantFormat{}, fmt.Errorf(
			"%w: image format %q already exists with different content",
			catalog.ErrConflict,
			publishedFormat.Format,
		)
	}
	publishedMaterialization, ok := findIncusMaterialization(existing.IncusMaterializations, publishedFormat.ID)
	if input.IncusMaterialization == nil {
		if ok && publishedMaterialization.TombstonedAt == nil {
			return catalog.ImageVariantFormat{}, fmt.Errorf(
				"%w: incus materialization already exists for direct-only publication",
				catalog.ErrConflict,
			)
		}

		return publishedFormat, nil
	}
	if !ok {
		return catalog.ImageVariantFormat{}, fmt.Errorf(
			"%w: incus materialization cannot be added after image format publication",
			catalog.ErrConflict,
		)
	}
	if publishedMaterialization.TombstonedAt != nil {
		return catalog.ImageVariantFormat{}, fmt.Errorf("%w: incus materialization is tombstoned", catalog.ErrConflict)
	}
	if !samePublishedIncusMaterialization(publishedMaterialization, *input.IncusMaterialization) {
		return catalog.ImageVariantFormat{}, fmt.Errorf(
			"%w: incus materialization already exists with different content",
			catalog.ErrConflict,
		)
	}

	return publishedFormat, nil
}

func insertMissingPublicationFormat(
	ctx context.Context,
	tx *transaction,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariantFormat, error) {
	if err := insertPublicationCASBlobs(ctx, tx, input, input.CompletedAt); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if err := insertImageVariantFormat(ctx, tx, input.Format, input.CompletedAt); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if input.IncusMaterialization == nil {
		return input.Format, nil
	}
	if err := insertIncusMaterialization(ctx, tx, *input.IncusMaterialization, input.CompletedAt); err != nil {
		return catalog.ImageVariantFormat{}, err
	}

	return input.Format, nil
}

func findImageVariantFormat(
	formats []catalog.ImageVariantFormat,
	imageFormat catalog.ImageFormat,
) (catalog.ImageVariantFormat, bool) {
	for _, format := range formats {
		if format.Format == imageFormat {
			return format, true
		}
	}

	return catalog.ImageVariantFormat{}, false
}

func findIncusMaterialization(
	materializations []catalog.IncusMaterialization,
	formatID catalog.ImageVariantFormatID,
) (catalog.IncusMaterialization, bool) {
	for _, materialization := range materializations {
		if materialization.ImageFormatID == formatID {
			return materialization, true
		}
	}

	return catalog.IncusMaterialization{}, false
}

func insertPublicationCASBlobs(
	ctx context.Context,
	tx *transaction,
	input catalog.CompletePublicationInput,
	createdAt time.Time,
) error {
	if err := insertCatalogCASBlob(
		ctx,
		tx,
		input.Format.BlobDigest,
		input.Format.SizeBytes,
		input.Format.CASPath,
		createdAt,
	); err != nil {
		return err
	}
	if input.IncusMaterialization == nil {
		return nil
	}

	return insertCatalogCASBlob(
		ctx,
		tx,
		input.IncusMaterialization.MetadataBlobDigest,
		input.IncusMaterialization.MetadataSizeBytes,
		input.IncusMaterialization.MetadataCASPath,
		createdAt,
	)
}

func insertCatalogCASBlob(
	ctx context.Context,
	tx *transaction,
	digest storage.Digest,
	sizeBytes int64,
	casPath string,
	createdAt time.Time,
) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (algorithm, digest) DO NOTHING
	`,
		storage.AlgorithmSHA256,
		digest.String(),
		sizeBytes,
		casPath,
		formatTimestamp(createdAt),
	)
	if err != nil {
		return fmt.Errorf("%w: insert cas blob %q: %w", catalog.ErrConflict, digest, err)
	}

	var size int64
	var path string
	err = tx.QueryRowContext(ctx, `
		SELECT size_bytes, cas_path
		FROM cas_blobs
		WHERE algorithm = ? AND digest = ?
	`, storage.AlgorithmSHA256, digest.String()).Scan(&size, &path)
	if err == nil {
		if size != sizeBytes || path != casPath {
			return fmt.Errorf("%w: cas blob %q already has different metadata",
				catalog.ErrConflict,
				digest,
			)
		}

		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read cas blob %q: %w", digest, err)
	}

	return fmt.Errorf("%w: cas blob %q was not created", catalog.ErrConflict, digest)
}

func insertPublishedImageVariant(ctx context.Context, tx *transaction, input catalog.CompletePublicationInput) error {
	variant := input.Variant
	_, err := tx.ExecContext(ctx, `
		INSERT INTO image_variants (
			id, release_version_id, os, os_release, architecture, variant, description,
			published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		variant.ID,
		variant.ReleaseVersionID,
		variant.Identity.OS,
		sqlNullableString(variant.OSRelease),
		variant.Identity.Architecture,
		variant.Identity.Variant,
		sqlNullableString(variant.Description),
		formatTimestamp(input.CompletedAt),
		formatTimestamp(input.CompletedAt),
		formatTimestamp(input.CompletedAt),
	)
	if err != nil {
		return fmt.Errorf("%w: insert image variant: %w", catalog.ErrConflict, err)
	}

	return nil
}

func insertImageVariantFormat(
	ctx context.Context,
	tx *transaction,
	format catalog.ImageVariantFormat,
	publishedAt time.Time,
) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO image_variant_formats (
			id, image_variant_id, format, blob_algorithm, blob_digest, source_sha256,
			source_filename, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		format.ID,
		format.ImageVariantID,
		format.Format,
		storage.AlgorithmSHA256,
		format.BlobDigest.String(),
		format.SourceSHA256.String(),
		format.SourceFilename,
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
	)
	if err != nil {
		return fmt.Errorf("%w: insert image format %q: %w", catalog.ErrConflict, format.Format, err)
	}

	return nil
}

func insertIncusMaterialization(
	ctx context.Context,
	tx *transaction,
	materialization catalog.IncusMaterialization,
	publishedAt time.Time,
) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO incus_image_materializations (
			id, image_format_id, metadata_blob_algorithm, metadata_blob_digest,
			metadata_source_sha256, simplestreams_architecture, simplestreams_serial,
			simplestreams_product_key, incus_fingerprint, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		materialization.ID,
		materialization.ImageFormatID,
		storage.AlgorithmSHA256,
		materialization.MetadataBlobDigest.String(),
		materialization.MetadataSourceSHA256.String(),
		materialization.SimplestreamsArchitecture,
		materialization.SimplestreamsSerial,
		materialization.SimplestreamsProductKey,
		materialization.IncusFingerprint,
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
	)
	if err != nil {
		return fmt.Errorf("%w: insert incus materialization %q: %w",
			catalog.ErrConflict,
			materialization.ID,
			err,
		)
	}

	return nil
}

func completePublicationJob(
	ctx context.Context,
	tx *transaction,
	jobID catalog.JobID,
	variantID catalog.ImageVariantID,
	formatID catalog.ImageVariantFormatID,
	completedAt time.Time,
) error {
	if err := updatePublicationJobResult(ctx, tx, jobID, variantID, formatID); err != nil {
		return err
	}

	result, err := tx.ExecContext(ctx, `
		UPDATE jobs
		SET
			state = ?,
			phase = ?,
			progress_percent = 100,
			failure_message = NULL,
			updated_at = ?,
			finished_at = ?
		WHERE id = ?
			AND state NOT IN ('succeeded', 'failed')
	`,
		catalog.JobSucceeded,
		catalog.JobPhasePublished,
		formatTimestamp(completedAt),
		formatTimestamp(completedAt),
		jobID,
	)
	if err != nil {
		return fmt.Errorf("mark publication job succeeded: %w", err)
	}

	return requireAffected(result, "job")
}

func samePublishedVariantMetadata(existing catalog.ImageVariant, requested catalog.ImageVariant) bool {
	return existing.ReleaseVersionID == requested.ReleaseVersionID &&
		existing.Identity == requested.Identity &&
		existing.OSRelease == requested.OSRelease &&
		existing.Description == requested.Description
}

func samePublishedFormatMetadata(
	existing catalog.ImageVariantFormat,
	requested catalog.ImageVariantFormat,
) bool {
	return existing.Format == requested.Format &&
		existing.BlobDigest == requested.BlobDigest &&
		existing.SourceSHA256 == requested.SourceSHA256 &&
		existing.SourceFilename == requested.SourceFilename &&
		existing.SizeBytes == requested.SizeBytes &&
		existing.CASPath == requested.CASPath
}

func samePublishedIncusMaterialization(
	existing catalog.IncusMaterialization,
	requested catalog.IncusMaterialization,
) bool {
	return existing.MetadataBlobDigest == requested.MetadataBlobDigest &&
		existing.MetadataSourceSHA256 == requested.MetadataSourceSHA256 &&
		existing.MetadataSizeBytes == requested.MetadataSizeBytes &&
		existing.MetadataCASPath == requested.MetadataCASPath &&
		existing.SimplestreamsArchitecture == requested.SimplestreamsArchitecture &&
		existing.SimplestreamsSerial == requested.SimplestreamsSerial &&
		existing.SimplestreamsProductKey == requested.SimplestreamsProductKey &&
		existing.IncusFingerprint == requested.IncusFingerprint
}

func ensureRelease(ctx context.Context, tx *transaction, release catalog.Release, createdAt time.Time) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO releases (id, name, title, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (name) DO NOTHING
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

	var existing catalog.Release
	var title sql.NullString
	var description sql.NullString
	err = tx.QueryRowContext(ctx, `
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

	return fmt.Errorf("%w: release %q was not created", catalog.ErrConflict, release.Name)
}

func ensureReleaseVersion(
	ctx context.Context,
	tx *transaction,
	version catalog.ReleaseVersion,
	publishedAt time.Time,
) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO release_versions (
			id, release_id, version, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (release_id, version) DO NOTHING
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

	var existingID catalog.ReleaseVersionID
	var tombstonedAt sql.NullString
	err = tx.QueryRowContext(ctx, `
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

	return fmt.Errorf("%w: release version %q was not created", catalog.ErrConflict, version.Version)
}

func getImageVariantByIdentityTx(
	ctx context.Context,
	tx *transaction,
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
