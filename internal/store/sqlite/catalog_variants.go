package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"path"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const imageVariantColumns = `
	image_variants.id, releases.id, releases.name, release_versions.id, release_versions.version,
	image_variants.os, image_variants.os_release, image_variants.architecture,
	image_variants.simplestreams_architecture, image_variants.variant, image_variants.description,
	image_variants.image_type, image_variants.simplestreams_serial,
	image_variants.simplestreams_product_key, image_variants.incus_fingerprint,
	image_variants.published_at, image_variants.tombstoned_at, image_variants.tombstone_reason,
	image_variants.created_at, image_variants.updated_at
`

const imageVariantSelect = `
	SELECT ` + imageVariantColumns + `
	FROM image_variants
	JOIN release_versions ON release_versions.id = image_variants.release_version_id
	JOIN releases ON releases.id = release_versions.release_id
`

// GetImageVariant returns an image variant by ID.
func (store *Store) GetImageVariant(ctx context.Context, id catalog.ImageVariantID) (catalog.ImageVariant, error) {
	if err := id.Validate(); err != nil {
		return catalog.ImageVariant{}, err
	}

	return getImageVariant(ctx, store.db, "image_variants.id = ?", id)
}

// GetImageVariantByIdentity returns an image variant by immutable identity.
func (store *Store) GetImageVariantByIdentity(
	ctx context.Context,
	identity catalog.VariantIdentity,
) (catalog.ImageVariant, error) {
	if err := identity.Validate(); err != nil {
		return catalog.ImageVariant{}, err
	}

	return getImageVariant(ctx, store.db, `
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

func getImageVariant(ctx context.Context, q queryer, predicate string, args ...any) (catalog.ImageVariant, error) {
	query := imageVariantSelect + ` WHERE ` + predicate
	row := q.QueryRowContext(ctx, query, args...)

	variant, releaseID, err := scanImageVariant(row)
	if err != nil {
		return catalog.ImageVariant{}, mapNotFound(err, "image variant")
	}

	artifacts, err := listImageArtifacts(ctx, q, variant.ID)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	variant.Artifacts = artifacts

	aliases, err := listAliasesForReleaseVersion(
		ctx,
		q,
		releaseID,
		variant.Identity.ReleaseName,
		variant.ReleaseVersionID,
	)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	variant.Aliases = aliases

	return variant, nil
}

func scanImageVariant(scanner rowScanner) (catalog.ImageVariant, catalog.ReleaseID, error) {
	var variant catalog.ImageVariant
	var releaseID catalog.ReleaseID
	var osRelease sql.NullString
	var description sql.NullString
	var publishedAt string
	var tombstonedAt sql.NullString
	var tombstoneReason sql.NullString
	var createdAt string
	var updatedAt string

	err := scanner.Scan(
		&variant.ID,
		&releaseID,
		&variant.Identity.ReleaseName,
		&variant.ReleaseVersionID,
		&variant.Identity.Version,
		&variant.Identity.OS,
		&osRelease,
		&variant.Identity.Architecture,
		&variant.SimplestreamsArchitecture,
		&variant.Identity.Variant,
		&description,
		&variant.ImageType,
		&variant.SimplestreamsSerial,
		&variant.SimplestreamsProductKey,
		&variant.IncusFingerprint,
		&publishedAt,
		&tombstonedAt,
		&tombstoneReason,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return catalog.ImageVariant{}, "", err
	}

	var parseErr error
	variant.OSRelease = emptyWhenNull(osRelease)
	variant.Description = emptyWhenNull(description)
	variant.TombstoneReason = emptyWhenNull(tombstoneReason)
	variant.PublishedAt, parseErr = parseTimestamp(publishedAt)
	if parseErr != nil {
		return catalog.ImageVariant{}, "", parseErr
	}
	parsedTombstonedAt, ok, parseErr := parseOptionalTimestamp(tombstonedAt)
	if parseErr != nil {
		return catalog.ImageVariant{}, "", parseErr
	}
	if ok {
		variant.TombstonedAt = &parsedTombstonedAt
	}
	variant.CreatedAt, parseErr = parseTimestamp(createdAt)
	if parseErr != nil {
		return catalog.ImageVariant{}, "", parseErr
	}
	variant.UpdatedAt, parseErr = parseTimestamp(updatedAt)
	if parseErr != nil {
		return catalog.ImageVariant{}, "", parseErr
	}

	return variant, releaseID, nil
}

func listImageArtifacts(
	ctx context.Context,
	q queryer,
	variantID catalog.ImageVariantID,
) ([]catalog.ImageArtifact, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT
			image_variant_artifacts.artifact_type,
			image_variant_artifacts.blob_digest,
			image_variant_artifacts.source_sha256,
			cas_blobs.size_bytes,
			cas_blobs.cas_path,
			image_variant_artifacts.simplestreams_item_name,
			image_variant_artifacts.simplestreams_ftype
		FROM image_variant_artifacts
		JOIN cas_blobs
			ON cas_blobs.algorithm = image_variant_artifacts.blob_algorithm
			AND cas_blobs.digest = image_variant_artifacts.blob_digest
		WHERE image_variant_artifacts.image_variant_id = ?
		ORDER BY image_variant_artifacts.artifact_type
	`, variantID)
	if err != nil {
		return nil, fmt.Errorf("list image artifacts: %w", err)
	}
	defer rows.Close()

	var artifacts []catalog.ImageArtifact
	for rows.Next() {
		artifact, err := scanImageArtifact(rows)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list image artifacts: %w", err)
	}

	return artifacts, nil
}

func scanImageArtifact(scanner rowScanner) (catalog.ImageArtifact, error) {
	var artifact catalog.ImageArtifact
	var blobDigest string
	var sourceSHA256 string

	if err := scanner.Scan(
		&artifact.Type,
		&blobDigest,
		&sourceSHA256,
		&artifact.SizeBytes,
		&artifact.CASPath,
		&artifact.SimplestreamsItemName,
		&artifact.SimplestreamsFType,
	); err != nil {
		return catalog.ImageArtifact{}, fmt.Errorf("scan image artifact: %w", err)
	}

	digest, err := cas.ParseSHA256Digest(blobDigest)
	if err != nil {
		return catalog.ImageArtifact{}, fmt.Errorf("parse blob digest: %w", err)
	}
	artifact.BlobDigest = digest

	sourceDigest, err := cas.ParseSHA256Digest(sourceSHA256)
	if err != nil {
		return catalog.ImageArtifact{}, fmt.Errorf("parse source digest: %w", err)
	}
	artifact.SourceSHA256 = sourceDigest

	return artifact, nil
}

func materializedAliasName(releaseName string, alias string) string {
	return path.Join(releaseName, alias)
}
