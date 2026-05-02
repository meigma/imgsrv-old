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

type casBlobInput struct {
	digest    cas.Digest
	sizeBytes int64
	casPath   string
}

// CompletePublication commits verified publication work into visible catalog state.
func (store *Store) CompletePublication(
	ctx context.Context,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariant, error) {
	if err := input.Validate(); err != nil {
		return catalog.ImageVariant{}, err
	}

	job, err := store.getPublicationJob(ctx, input.JobID)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	if validateErr := validatePublicationJobForCompletion(job, input); validateErr != nil {
		return catalog.ImageVariant{}, validateErr
	}

	identityStatements, err := store.releaseIdentityStatements(ctx, input)
	if err != nil {
		return catalog.ImageVariant{}, err
	}

	existing, err := store.GetImageVariantByIdentity(ctx, input.Variant.Identity)
	if err == nil {
		return store.completeExistingPublication(ctx, identityStatements, existing, input)
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return catalog.ImageVariant{}, err
	}

	return store.insertNewPublication(ctx, identityStatements, input)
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

func (store *Store) completeExistingPublication(
	ctx context.Context,
	identityStatements []statement,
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

	formatStatements, publishedFormat, err := store.existingPublicationFormatStatements(ctx, existing, input)
	if err != nil {
		return catalog.ImageVariant{}, err
	}

	statements := append([]statement{}, identityStatements...)
	statements = append(statements, formatStatements...)
	aliasStatements, err := store.aliasAssignmentStatements(
		ctx,
		input.Release,
		input.ReleaseVersion.ID,
		input.JobID,
		input.Aliases,
		formatTimestamp(input.CompletedAt),
	)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	statements = append(statements, aliasStatements...)
	statements = append(
		statements,
		updatePublicationJobResultStatement(input.JobID, existing.ID, publishedFormat.ID),
		markPublicationJobSucceededStatement(
			input.JobID,
			existing.ID,
			publishedFormat.ID,
			input.Variant.Identity,
			input.Format.Format,
			input.CompletedAt,
		),
	)

	results, err := store.client.execute(ctx, true, statements)
	if err != nil {
		return catalog.ImageVariant{}, mapRqliteConflict(err, "complete existing publication")
	}
	if err := store.requirePublicationCompleted(ctx, results[len(results)-1], input.JobID); err != nil {
		return catalog.ImageVariant{}, err
	}

	return store.GetImageVariant(ctx, existing.ID)
}

func (store *Store) insertNewPublication(
	ctx context.Context,
	identityStatements []statement,
	input catalog.CompletePublicationInput,
) (catalog.ImageVariant, error) {
	statements := append([]statement{}, identityStatements...)
	casBlobStatements, err := store.insertPublicationCASBlobStatements(ctx, input, input.CompletedAt)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	statements = append(statements, casBlobStatements...)
	statements = append(statements, insertPublishedImageVariantStatement(input))
	statements = append(statements, insertImageVariantFormatStatement(input.Format, input.CompletedAt))
	if input.IncusMaterialization != nil {
		statements = append(
			statements,
			insertIncusMaterializationStatement(*input.IncusMaterialization, input.CompletedAt),
		)
	}

	aliasStatements, err := store.aliasAssignmentStatements(
		ctx,
		input.Release,
		input.ReleaseVersion.ID,
		input.JobID,
		input.Aliases,
		formatTimestamp(input.CompletedAt),
	)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	statements = append(statements, aliasStatements...)
	statements = append(
		statements,
		updatePublicationJobResultStatement(input.JobID, input.Variant.ID, input.Format.ID),
		markPublicationJobSucceededStatement(
			input.JobID,
			input.Variant.ID,
			input.Format.ID,
			input.Variant.Identity,
			input.Format.Format,
			input.CompletedAt,
		),
	)

	results, err := store.client.execute(ctx, true, statements)
	if err != nil {
		return catalog.ImageVariant{}, mapRqliteConflict(err, "complete new publication")
	}
	if err := store.requirePublicationCompleted(ctx, results[len(results)-1], input.JobID); err != nil {
		return catalog.ImageVariant{}, err
	}

	return store.GetImageVariant(ctx, input.Variant.ID)
}

func (store *Store) existingPublicationFormatStatements(
	ctx context.Context,
	existing catalog.ImageVariant,
	input catalog.CompletePublicationInput,
) ([]statement, catalog.ImageVariantFormat, error) {
	publishedFormat, ok := findImageVariantFormat(existing.Formats, input.Format.Format)
	if !ok {
		statements, err := store.insertPublicationCASBlobStatements(ctx, input, input.CompletedAt)
		if err != nil {
			return nil, catalog.ImageVariantFormat{}, err
		}
		statements = append(statements, insertImageVariantFormatStatement(input.Format, input.CompletedAt))
		if input.IncusMaterialization != nil {
			statements = append(
				statements,
				insertIncusMaterializationStatement(*input.IncusMaterialization, input.CompletedAt),
			)
		}

		return statements, input.Format, nil
	}

	if publishedFormat.TombstonedAt != nil {
		return nil, catalog.ImageVariantFormat{}, fmt.Errorf("%w: image format %q is tombstoned",
			catalog.ErrConflict,
			publishedFormat.Format,
		)
	}
	if !samePublishedFormatMetadata(publishedFormat, input.Format) {
		return nil, catalog.ImageVariantFormat{}, fmt.Errorf(
			"%w: image format %q already exists with different content",
			catalog.ErrConflict,
			publishedFormat.Format,
		)
	}
	publishedMaterialization, ok := findIncusMaterialization(existing.IncusMaterializations, publishedFormat.ID)
	if input.IncusMaterialization == nil {
		if ok && publishedMaterialization.TombstonedAt == nil {
			return nil, catalog.ImageVariantFormat{}, fmt.Errorf(
				"%w: incus materialization already exists for direct-only publication",
				catalog.ErrConflict,
			)
		}

		return nil, publishedFormat, nil
	}
	if !ok {
		return nil, catalog.ImageVariantFormat{}, fmt.Errorf(
			"%w: incus materialization cannot be added after image format publication",
			catalog.ErrConflict,
		)
	}
	if publishedMaterialization.TombstonedAt != nil {
		return nil, catalog.ImageVariantFormat{}, fmt.Errorf(
			"%w: incus materialization is tombstoned",
			catalog.ErrConflict,
		)
	}
	if !samePublishedIncusMaterialization(publishedMaterialization, *input.IncusMaterialization) {
		return nil, catalog.ImageVariantFormat{}, fmt.Errorf(
			"%w: incus materialization already exists with different content",
			catalog.ErrConflict,
		)
	}

	return nil, publishedFormat, nil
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

func (store *Store) releaseIdentityStatements(
	ctx context.Context,
	input catalog.CompletePublicationInput,
) ([]statement, error) {
	statements, err := store.ensureReleaseStatements(ctx, input.Release, input.CompletedAt)
	if err != nil {
		return nil, err
	}
	versionStatements, err := store.ensureReleaseVersionStatements(ctx, input.ReleaseVersion, input.CompletedAt)
	if err != nil {
		return nil, err
	}
	statements = append(statements, versionStatements...)

	return statements, nil
}

func (store *Store) ensureReleaseStatements(
	ctx context.Context,
	release catalog.Release,
	createdAt time.Time,
) ([]statement, error) {
	rows, err := store.client.query(ctx, `
		SELECT id, name, title, description
		FROM releases
		WHERE name = ?
	`, release.Name)
	if err != nil {
		return nil, fmt.Errorf("read release %q: %w", release.Name, err)
	}
	if len(rows) > 0 {
		existingID, err := releaseIDValue(rows[0], "id")
		if err != nil {
			return nil, err
		}
		title, err := optionalStringValue(rows[0], "title")
		if err != nil {
			return nil, err
		}
		description, err := optionalStringValue(rows[0], "description")
		if err != nil {
			return nil, err
		}
		if existingID != release.ID || title != release.Title || description != release.Description {
			return nil, fmt.Errorf("%w: release %q already exists with different metadata",
				catalog.ErrConflict,
				release.Name,
			)
		}

		return nil, nil
	}

	return []statement{sqlStatement(`
		INSERT INTO releases (id, name, title, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		release.ID,
		release.Name,
		sqlNullableString(release.Title),
		sqlNullableString(release.Description),
		formatTimestamp(createdAt),
		formatTimestamp(createdAt),
	)}, nil
}

func (store *Store) ensureReleaseVersionStatements(
	ctx context.Context,
	version catalog.ReleaseVersion,
	publishedAt time.Time,
) ([]statement, error) {
	rows, err := store.client.query(ctx, `
		SELECT id, tombstoned_at
		FROM release_versions
		WHERE release_id = ? AND version = ?
	`, version.ReleaseID, version.Version)
	if err != nil {
		return nil, fmt.Errorf("read release version %q: %w", version.Version, err)
	}
	if len(rows) > 0 {
		existingID, err := releaseVersionIDValue(rows[0], "id")
		if err != nil {
			return nil, err
		}
		if existingID != version.ID {
			return nil, fmt.Errorf("%w: release version %q already exists with different id",
				catalog.ErrConflict,
				version.Version,
			)
		}
		tombstonedAt, err := optionalStringValue(rows[0], "tombstoned_at")
		if err != nil {
			return nil, err
		}
		if tombstonedAt != "" {
			return nil, fmt.Errorf("%w: release version %q is tombstoned", catalog.ErrConflict, version.Version)
		}

		return nil, nil
	}

	return []statement{sqlStatement(`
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
	)}, nil
}

func (store *Store) insertPublicationCASBlobStatements(
	ctx context.Context,
	input catalog.CompletePublicationInput,
	createdAt time.Time,
) ([]statement, error) {
	blobs := []casBlobInput{{
		digest:    input.Format.BlobDigest,
		sizeBytes: input.Format.SizeBytes,
		casPath:   input.Format.CASPath,
	}}
	if input.IncusMaterialization != nil {
		blobs = append(blobs, casBlobInput{
			digest:    input.IncusMaterialization.MetadataBlobDigest,
			sizeBytes: input.IncusMaterialization.MetadataSizeBytes,
			casPath:   input.IncusMaterialization.MetadataCASPath,
		})
	}

	statements := make([]statement, 0, len(blobs))
	seen := make(map[string]casBlobInput, len(blobs))
	for _, blob := range blobs {
		key := blob.digest.String()
		previous, ok := seen[key]
		if ok {
			if previous.sizeBytes != blob.sizeBytes || previous.casPath != blob.casPath {
				return nil, fmt.Errorf("%w: cas blob %q already has different metadata",
					catalog.ErrConflict,
					blob.digest,
				)
			}
			continue
		}
		seen[key] = blob
		insertStatement, ok, insertErr := store.insertCASBlobStatement(ctx, blob, createdAt)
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
	blob casBlobInput,
	createdAt time.Time,
) (statement, bool, error) {
	rows, err := store.client.query(ctx, `
		SELECT size_bytes, cas_path
		FROM cas_blobs
		WHERE algorithm = ? AND digest = ?
	`, cas.AlgorithmSHA256, blob.digest.String())
	if err != nil {
		return statement{}, false, fmt.Errorf("read cas blob %q: %w", blob.digest, err)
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
		if size != blob.sizeBytes || path != blob.casPath {
			return statement{}, false, fmt.Errorf("%w: cas blob %q already has different metadata",
				catalog.ErrConflict,
				blob.digest,
			)
		}

		return statement{}, false, nil
	}

	return sqlStatement(`
		INSERT INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
		VALUES (?, ?, ?, ?, ?)
	`,
		cas.AlgorithmSHA256,
		blob.digest.String(),
		blob.sizeBytes,
		blob.casPath,
		formatTimestamp(createdAt),
	), true, nil
}

func insertPublishedImageVariantStatement(input catalog.CompletePublicationInput) statement {
	variant := input.Variant

	return sqlStatement(`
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
}

func insertImageVariantFormatStatement(
	format catalog.ImageVariantFormat,
	publishedAt time.Time,
) statement {
	return sqlStatement(`
		INSERT INTO image_variant_formats (
			id, image_variant_id, format, blob_algorithm, blob_digest, source_sha256,
			source_filename, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		format.ID,
		format.ImageVariantID,
		format.Format,
		cas.AlgorithmSHA256,
		format.BlobDigest.String(),
		format.SourceSHA256.String(),
		format.SourceFilename,
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
	)
}

func insertIncusMaterializationStatement(
	materialization catalog.IncusMaterialization,
	publishedAt time.Time,
) statement {
	return sqlStatement(`
		INSERT INTO incus_image_materializations (
			id, image_format_id, metadata_blob_algorithm, metadata_blob_digest,
			metadata_source_sha256, simplestreams_architecture, simplestreams_serial,
			simplestreams_product_key, incus_fingerprint, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		materialization.ID,
		materialization.ImageFormatID,
		cas.AlgorithmSHA256,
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
}

func markPublicationJobSucceededStatement(
	jobID catalog.JobID,
	variantID catalog.ImageVariantID,
	formatID catalog.ImageVariantFormatID,
	identity catalog.VariantIdentity,
	format catalog.ImageFormat,
	completedAt time.Time,
) statement {
	return sqlStatement(`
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
			AND EXISTS (
				SELECT 1
				FROM publication_jobs
				WHERE publication_jobs.job_id = jobs.id
					AND publication_jobs.release_name = ?
					AND publication_jobs.version = ?
					AND publication_jobs.os = ?
					AND publication_jobs.architecture = ?
					AND publication_jobs.variant = ?
					AND publication_jobs.format = ?
					AND publication_jobs.image_variant_id = ?
					AND publication_jobs.image_format_id = ?
			)
	`,
		catalog.JobSucceeded,
		catalog.JobPhasePublished,
		formatTimestamp(completedAt),
		formatTimestamp(completedAt),
		jobID,
		identity.ReleaseName,
		identity.Version,
		identity.OS,
		identity.Architecture,
		identity.Variant,
		format,
		variantID,
		formatID,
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
	if jobTerminal(job.State) {
		return fmt.Errorf("%w: publication job %q is already terminal", catalog.ErrConflict, jobID)
	}

	return fmt.Errorf("%w: publication job %q preconditions changed", catalog.ErrConflict, jobID)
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
