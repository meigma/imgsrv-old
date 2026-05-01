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

func (store *Store) completeExistingPublication(
	ctx context.Context,
	identityStatements []statement,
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

	statements := append([]statement{}, identityStatements...)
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
		markJobPublishedStatement(input.JobID, existing.ID, input.Variant.Identity, input.CompletedAt),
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
	casBlobStatements, err := store.insertCASBlobStatements(ctx, input.Artifacts, input.CompletedAt)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	statements = append(statements, casBlobStatements...)
	statements = append(statements, insertPublishedImageVariantStatement(input))
	statements = append(statements, insertImageArtifactStatements(input.Variant.ID, input.Artifacts)...)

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
		markJobPublishedStatement(input.JobID, input.Variant.ID, input.Variant.Identity, input.CompletedAt),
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

func insertPublishedImageVariantStatement(input catalog.CompletePublicationInput) statement {
	variant := input.Variant

	return sqlStatement(`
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
}

func insertImageArtifactStatements(
	variantID catalog.ImageVariantID,
	artifacts []catalog.ImageArtifact,
) []statement {
	statements := make([]statement, 0, len(artifacts))
	for _, artifact := range artifacts {
		statements = append(statements, sqlStatement(`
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
		))
	}

	return statements
}

func markJobPublishedStatement(
	jobID catalog.JobID,
	variantID catalog.ImageVariantID,
	identity catalog.VariantIdentity,
	completedAt time.Time,
) statement {
	return sqlStatement(`
		UPDATE publication_jobs
		SET
			state = ?,
			progress_percent = 100,
			image_variant_id = ?,
			failure_message = NULL,
			updated_at = ?,
			finished_at = ?
		WHERE id = ?
			AND release_name = ?
			AND version = ?
			AND os = ?
			AND architecture = ?
			AND variant = ?
			AND (image_variant_id IS NULL OR image_variant_id = ?)
	`,
		catalog.JobPublished,
		variantID,
		formatTimestamp(completedAt),
		formatTimestamp(completedAt),
		jobID,
		identity.ReleaseName,
		identity.Version,
		identity.OS,
		identity.Architecture,
		identity.Variant,
		variantID,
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
