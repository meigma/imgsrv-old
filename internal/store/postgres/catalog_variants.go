package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"path"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/storage"
)

const imageVariantColumns = `
	image_variants.id, releases.id, releases.name, release_versions.id, release_versions.version,
	image_variants.os, image_variants.os_release, image_variants.architecture,
	image_variants.variant, image_variants.description, image_variants.published_at,
	image_variants.tombstoned_at, image_variants.tombstone_reason, image_variants.created_at,
	image_variants.updated_at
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

	formats, err := listImageFormats(ctx, q, variant.ID)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	variant.Formats = formats

	materializations, err := listIncusMaterializationsForVariant(ctx, q, variant.ID)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	variant.IncusMaterializations = materializations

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
		&variant.Identity.Variant,
		&description,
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

func listImageFormats(
	ctx context.Context,
	q queryer,
	variantID catalog.ImageVariantID,
) ([]catalog.ImageVariantFormat, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT
			image_variant_formats.id,
			image_variant_formats.image_variant_id,
			image_variant_formats.format,
			image_variant_formats.blob_digest,
			image_variant_formats.source_sha256,
			image_variant_formats.source_filename,
			cas_blobs.size_bytes,
			cas_blobs.cas_path,
			image_variant_formats.published_at,
			image_variant_formats.tombstoned_at,
			image_variant_formats.tombstone_reason,
			image_variant_formats.created_at,
			image_variant_formats.updated_at
		FROM image_variant_formats
		JOIN cas_blobs
			ON cas_blobs.algorithm = image_variant_formats.blob_algorithm
			AND cas_blobs.digest = image_variant_formats.blob_digest
		WHERE image_variant_formats.image_variant_id = ?
		ORDER BY image_variant_formats.format
	`, variantID)
	if err != nil {
		return nil, fmt.Errorf("list image formats: %w", err)
	}
	defer rows.Close()

	var formats []catalog.ImageVariantFormat
	for rows.Next() {
		format, err := scanImageFormat(rows)
		if err != nil {
			return nil, err
		}
		formats = append(formats, format)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list image formats: %w", err)
	}

	return formats, nil
}

func scanImageFormat(scanner rowScanner) (catalog.ImageVariantFormat, error) {
	var format catalog.ImageVariantFormat
	var blobDigest string
	var sourceSHA256 string
	var publishedAt string
	var tombstonedAt sql.NullString
	var tombstoneReason sql.NullString
	var createdAt string
	var updatedAt string

	if err := scanner.Scan(
		&format.ID,
		&format.ImageVariantID,
		&format.Format,
		&blobDigest,
		&sourceSHA256,
		&format.SourceFilename,
		&format.SizeBytes,
		&format.CASPath,
		&publishedAt,
		&tombstonedAt,
		&tombstoneReason,
		&createdAt,
		&updatedAt,
	); err != nil {
		return catalog.ImageVariantFormat{}, fmt.Errorf("scan image format: %w", err)
	}

	var err error
	format.BlobDigest, err = storage.ParseSHA256Digest(blobDigest)
	if err != nil {
		return catalog.ImageVariantFormat{}, fmt.Errorf("parse blob digest: %w", err)
	}
	format.SourceSHA256, err = storage.ParseSHA256Digest(sourceSHA256)
	if err != nil {
		return catalog.ImageVariantFormat{}, fmt.Errorf("parse source digest: %w", err)
	}
	format.TombstoneReason = emptyWhenNull(tombstoneReason)
	format.PublishedAt, err = parseTimestamp(publishedAt)
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	parsedTombstonedAt, ok, err := parseOptionalTimestamp(tombstonedAt)
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if ok {
		format.TombstonedAt = &parsedTombstonedAt
	}
	format.CreatedAt, err = parseTimestamp(createdAt)
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	format.UpdatedAt, err = parseTimestamp(updatedAt)
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}

	return format, nil
}

func listIncusMaterializationsForVariant(
	ctx context.Context,
	q queryer,
	variantID catalog.ImageVariantID,
) ([]catalog.IncusMaterialization, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT
			incus_image_materializations.id,
			incus_image_materializations.image_format_id,
			incus_image_materializations.metadata_blob_digest,
			incus_image_materializations.metadata_source_sha256,
			cas_blobs.size_bytes,
			cas_blobs.cas_path,
			incus_image_materializations.simplestreams_architecture,
			incus_image_materializations.simplestreams_serial,
			incus_image_materializations.simplestreams_product_key,
			incus_image_materializations.incus_fingerprint,
			incus_image_materializations.published_at,
			incus_image_materializations.tombstoned_at,
			incus_image_materializations.tombstone_reason,
			incus_image_materializations.created_at,
			incus_image_materializations.updated_at
		FROM incus_image_materializations
		JOIN image_variant_formats
			ON image_variant_formats.id = incus_image_materializations.image_format_id
		JOIN cas_blobs
			ON cas_blobs.algorithm = incus_image_materializations.metadata_blob_algorithm
			AND cas_blobs.digest = incus_image_materializations.metadata_blob_digest
		WHERE image_variant_formats.image_variant_id = ?
		ORDER BY incus_image_materializations.simplestreams_product_key
	`, variantID)
	if err != nil {
		return nil, fmt.Errorf("list incus materializations: %w", err)
	}
	defer rows.Close()

	var materializations []catalog.IncusMaterialization
	for rows.Next() {
		materialization, err := scanIncusMaterialization(rows)
		if err != nil {
			return nil, err
		}
		materializations = append(materializations, materialization)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list incus materializations: %w", err)
	}

	return materializations, nil
}

func scanIncusMaterialization(scanner rowScanner) (catalog.IncusMaterialization, error) {
	var materialization catalog.IncusMaterialization
	var metadataBlobDigest string
	var metadataSourceSHA256 string
	var publishedAt string
	var tombstonedAt sql.NullString
	var tombstoneReason sql.NullString
	var createdAt string
	var updatedAt string

	if err := scanner.Scan(
		&materialization.ID,
		&materialization.ImageFormatID,
		&metadataBlobDigest,
		&metadataSourceSHA256,
		&materialization.MetadataSizeBytes,
		&materialization.MetadataCASPath,
		&materialization.SimplestreamsArchitecture,
		&materialization.SimplestreamsSerial,
		&materialization.SimplestreamsProductKey,
		&materialization.IncusFingerprint,
		&publishedAt,
		&tombstonedAt,
		&tombstoneReason,
		&createdAt,
		&updatedAt,
	); err != nil {
		return catalog.IncusMaterialization{}, fmt.Errorf("scan incus materialization: %w", err)
	}

	var err error
	materialization.MetadataBlobDigest, err = storage.ParseSHA256Digest(metadataBlobDigest)
	if err != nil {
		return catalog.IncusMaterialization{}, fmt.Errorf("parse metadata blob digest: %w", err)
	}
	materialization.MetadataSourceSHA256, err = storage.ParseSHA256Digest(metadataSourceSHA256)
	if err != nil {
		return catalog.IncusMaterialization{}, fmt.Errorf("parse metadata source digest: %w", err)
	}
	materialization.TombstoneReason = emptyWhenNull(tombstoneReason)
	materialization.PublishedAt, err = parseTimestamp(publishedAt)
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}
	parsedTombstonedAt, ok, err := parseOptionalTimestamp(tombstonedAt)
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if ok {
		materialization.TombstonedAt = &parsedTombstonedAt
	}
	materialization.CreatedAt, err = parseTimestamp(createdAt)
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}
	materialization.UpdatedAt, err = parseTimestamp(updatedAt)
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}

	return materialization, nil
}

func materializedAliasName(releaseName string, alias string) string {
	return path.Join(releaseName, alias)
}
