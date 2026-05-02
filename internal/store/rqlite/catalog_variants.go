package rqlite

import (
	"context"
	"fmt"
	"path"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const imageVariantSelectColumns = `
	image_variants.id AS id,
	releases.id AS release_id,
	releases.name AS release_name,
	release_versions.id AS release_version_id,
	release_versions.version AS version,
	image_variants.os AS os,
	image_variants.os_release AS os_release,
	image_variants.architecture AS architecture,
	image_variants.variant AS variant,
	image_variants.description AS description,
	image_variants.published_at AS published_at,
	image_variants.tombstoned_at AS tombstoned_at,
	image_variants.tombstone_reason AS tombstone_reason,
	image_variants.created_at AS created_at,
	image_variants.updated_at AS updated_at
`

const imageVariantSelect = `
	SELECT ` + imageVariantSelectColumns + `
	FROM image_variants
	JOIN release_versions ON release_versions.id = image_variants.release_version_id
	JOIN releases ON releases.id = release_versions.release_id
`

// GetImageVariant returns an image variant by ID.
func (store *Store) GetImageVariant(ctx context.Context, id catalog.ImageVariantID) (catalog.ImageVariant, error) {
	if err := id.Validate(); err != nil {
		return catalog.ImageVariant{}, err
	}

	return store.getImageVariant(ctx, "image_variants.id = ?", id)
}

// GetImageVariantByIdentity returns an image variant by immutable identity.
func (store *Store) GetImageVariantByIdentity(
	ctx context.Context,
	identity catalog.VariantIdentity,
) (catalog.ImageVariant, error) {
	if err := identity.Validate(); err != nil {
		return catalog.ImageVariant{}, err
	}

	return store.getImageVariant(ctx, `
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

func (store *Store) getImageVariant(
	ctx context.Context,
	predicate string,
	args ...any,
) (catalog.ImageVariant, error) {
	rows, err := store.client.query(ctx, imageVariantSelect+` WHERE `+predicate, args...)
	if err != nil {
		return catalog.ImageVariant{}, fmt.Errorf("get image variant: %w", err)
	}
	if len(rows) == 0 {
		return catalog.ImageVariant{}, fmt.Errorf("%w: image variant", catalog.ErrNotFound)
	}

	variant, releaseID, err := scanImageVariant(rows[0])
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	formats, err := store.listImageFormats(ctx, variant.ID)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	variant.Formats = formats

	materializations, err := store.listIncusMaterializationsForVariant(ctx, variant.ID)
	if err != nil {
		return catalog.ImageVariant{}, err
	}
	variant.IncusMaterializations = materializations

	aliases, err := store.listAliasesForReleaseVersion(
		ctx,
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

func scanImageVariant(row map[string]any) (catalog.ImageVariant, catalog.ReleaseID, error) {
	var variant catalog.ImageVariant
	var releaseID catalog.ReleaseID
	var err error

	if variant.ID, err = imageVariantIDValue(row, "id"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if releaseID, err = releaseIDValue(row, "release_id"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.Identity.ReleaseName, err = stringValue(row, "release_name"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.ReleaseVersionID, err = releaseVersionIDValue(row, "release_version_id"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.Identity.Version, err = stringValue(row, "version"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.Identity.OS, err = stringValue(row, "os"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.OSRelease, err = optionalStringValue(row, "os_release"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.Identity.Architecture, err = stringValue(row, "architecture"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.Identity.Variant, err = stringValue(row, "variant"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.Description, err = optionalStringValue(row, "description"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	publishedAt, err := stringValue(row, "published_at")
	if err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.PublishedAt, err = parseTimestamp(publishedAt); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.TombstonedAt, err = optionalTimestampValue(row, "tombstoned_at"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.TombstoneReason, err = optionalStringValue(row, "tombstone_reason"); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	createdAt, err := stringValue(row, "created_at")
	if err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.CreatedAt, err = parseTimestamp(createdAt); err != nil {
		return catalog.ImageVariant{}, "", err
	}
	updatedAt, err := stringValue(row, "updated_at")
	if err != nil {
		return catalog.ImageVariant{}, "", err
	}
	if variant.UpdatedAt, err = parseTimestamp(updatedAt); err != nil {
		return catalog.ImageVariant{}, "", err
	}

	return variant, releaseID, nil
}

func (store *Store) listImageFormats(
	ctx context.Context,
	variantID catalog.ImageVariantID,
) ([]catalog.ImageVariantFormat, error) {
	rows, err := store.client.query(ctx, `
		SELECT
			image_variant_formats.id AS id,
			image_variant_formats.image_variant_id AS image_variant_id,
			image_variant_formats.format AS format,
			image_variant_formats.blob_digest AS blob_digest,
			image_variant_formats.source_sha256 AS source_sha256,
			image_variant_formats.source_filename AS source_filename,
			cas_blobs.size_bytes AS size_bytes,
			cas_blobs.cas_path AS cas_path,
			image_variant_formats.published_at AS published_at,
			image_variant_formats.tombstoned_at AS tombstoned_at,
			image_variant_formats.tombstone_reason AS tombstone_reason,
			image_variant_formats.created_at AS created_at,
			image_variant_formats.updated_at AS updated_at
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

	formats := make([]catalog.ImageVariantFormat, 0, len(rows))
	for _, row := range rows {
		format, err := scanImageFormat(row)
		if err != nil {
			return nil, err
		}
		formats = append(formats, format)
	}

	return formats, nil
}

func scanImageFormat(row map[string]any) (catalog.ImageVariantFormat, error) {
	var format catalog.ImageVariantFormat
	var err error

	if format.ID, err = imageVariantFormatIDValue(row, "id"); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if format.ImageVariantID, err = imageVariantIDValue(row, "image_variant_id"); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	imageFormat, err := stringValue(row, "format")
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	format.Format = catalog.ImageFormat(imageFormat)
	blobDigest, err := stringValue(row, "blob_digest")
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	format.BlobDigest, err = cas.ParseSHA256Digest(blobDigest)
	if err != nil {
		return catalog.ImageVariantFormat{}, fmt.Errorf("parse blob digest: %w", err)
	}
	sourceSHA256, err := stringValue(row, "source_sha256")
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	format.SourceSHA256, err = cas.ParseSHA256Digest(sourceSHA256)
	if err != nil {
		return catalog.ImageVariantFormat{}, fmt.Errorf("parse source digest: %w", err)
	}
	if format.SourceFilename, err = stringValue(row, "source_filename"); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if format.SizeBytes, err = int64Value(row, "size_bytes"); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if format.CASPath, err = stringValue(row, "cas_path"); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	publishedAt, err := stringValue(row, "published_at")
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if format.PublishedAt, err = parseTimestamp(publishedAt); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if format.TombstonedAt, err = optionalTimestampValue(row, "tombstoned_at"); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if format.TombstoneReason, err = optionalStringValue(row, "tombstone_reason"); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	createdAt, err := stringValue(row, "created_at")
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if format.CreatedAt, err = parseTimestamp(createdAt); err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	updatedAt, err := stringValue(row, "updated_at")
	if err != nil {
		return catalog.ImageVariantFormat{}, err
	}
	if format.UpdatedAt, err = parseTimestamp(updatedAt); err != nil {
		return catalog.ImageVariantFormat{}, err
	}

	return format, nil
}

func (store *Store) listIncusMaterializationsForVariant(
	ctx context.Context,
	variantID catalog.ImageVariantID,
) ([]catalog.IncusMaterialization, error) {
	rows, err := store.client.query(ctx, `
		SELECT
			incus_image_materializations.id AS id,
			incus_image_materializations.image_format_id AS image_format_id,
			incus_image_materializations.metadata_blob_digest AS metadata_blob_digest,
			incus_image_materializations.metadata_source_sha256 AS metadata_source_sha256,
			cas_blobs.size_bytes AS metadata_size_bytes,
			cas_blobs.cas_path AS metadata_cas_path,
			incus_image_materializations.simplestreams_architecture AS simplestreams_architecture,
			incus_image_materializations.simplestreams_serial AS simplestreams_serial,
			incus_image_materializations.simplestreams_product_key AS simplestreams_product_key,
			incus_image_materializations.incus_fingerprint AS incus_fingerprint,
			incus_image_materializations.published_at AS published_at,
			incus_image_materializations.tombstoned_at AS tombstoned_at,
			incus_image_materializations.tombstone_reason AS tombstone_reason,
			incus_image_materializations.created_at AS created_at,
			incus_image_materializations.updated_at AS updated_at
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

	materializations := make([]catalog.IncusMaterialization, 0, len(rows))
	for _, row := range rows {
		materialization, err := scanIncusMaterialization(row)
		if err != nil {
			return nil, err
		}
		materializations = append(materializations, materialization)
	}

	return materializations, nil
}

func scanIncusMaterialization(row map[string]any) (catalog.IncusMaterialization, error) {
	var materialization catalog.IncusMaterialization
	var err error

	if materialization.ID, err = incusMaterializationIDValue(row, "id"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.ImageFormatID, err = imageVariantFormatIDValue(row, "image_format_id"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	metadataBlobDigest, err := stringValue(row, "metadata_blob_digest")
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}
	materialization.MetadataBlobDigest, err = cas.ParseSHA256Digest(metadataBlobDigest)
	if err != nil {
		return catalog.IncusMaterialization{}, fmt.Errorf("parse metadata blob digest: %w", err)
	}
	metadataSourceSHA256, err := stringValue(row, "metadata_source_sha256")
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}
	materialization.MetadataSourceSHA256, err = cas.ParseSHA256Digest(metadataSourceSHA256)
	if err != nil {
		return catalog.IncusMaterialization{}, fmt.Errorf("parse metadata source digest: %w", err)
	}
	if materialization.MetadataSizeBytes, err = int64Value(row, "metadata_size_bytes"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.MetadataCASPath, err = stringValue(row, "metadata_cas_path"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.SimplestreamsArchitecture, err = stringValue(row, "simplestreams_architecture"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.SimplestreamsSerial, err = stringValue(row, "simplestreams_serial"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.SimplestreamsProductKey, err = stringValue(row, "simplestreams_product_key"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.IncusFingerprint, err = stringValue(row, "incus_fingerprint"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	publishedAt, err := stringValue(row, "published_at")
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.PublishedAt, err = parseTimestamp(publishedAt); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.TombstonedAt, err = optionalTimestampValue(row, "tombstoned_at"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.TombstoneReason, err = optionalStringValue(row, "tombstone_reason"); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	createdAt, err := stringValue(row, "created_at")
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.CreatedAt, err = parseTimestamp(createdAt); err != nil {
		return catalog.IncusMaterialization{}, err
	}
	updatedAt, err := stringValue(row, "updated_at")
	if err != nil {
		return catalog.IncusMaterialization{}, err
	}
	if materialization.UpdatedAt, err = parseTimestamp(updatedAt); err != nil {
		return catalog.IncusMaterialization{}, err
	}

	return materialization, nil
}

func scanAlias(row map[string]any) (catalog.Alias, error) {
	var alias catalog.Alias
	var err error

	if alias.Name, err = stringValue(row, "alias"); err != nil {
		return catalog.Alias{}, err
	}
	aliasType, err := stringValue(row, "alias_type")
	if err != nil {
		return catalog.Alias{}, err
	}
	alias.Type = catalog.AliasType(aliasType)
	if alias.ReleaseID, err = releaseIDValue(row, "release_id"); err != nil {
		return catalog.Alias{}, err
	}
	if alias.ReleaseVersionID, err = releaseVersionIDValue(row, "release_version_id"); err != nil {
		return catalog.Alias{}, err
	}

	return alias, nil
}

func releaseIDValue(row map[string]any, column string) (catalog.ReleaseID, error) {
	value, err := stringValue(row, column)
	if err != nil {
		return "", err
	}

	return catalog.ReleaseID(value), nil
}

func releaseVersionIDValue(row map[string]any, column string) (catalog.ReleaseVersionID, error) {
	value, err := stringValue(row, column)
	if err != nil {
		return "", err
	}

	return catalog.ReleaseVersionID(value), nil
}

func imageVariantIDValue(row map[string]any, column string) (catalog.ImageVariantID, error) {
	value, err := stringValue(row, column)
	if err != nil {
		return "", err
	}

	return catalog.ImageVariantID(value), nil
}

func imageVariantFormatIDValue(row map[string]any, column string) (catalog.ImageVariantFormatID, error) {
	value, err := stringValue(row, column)
	if err != nil {
		return "", err
	}

	return catalog.ImageVariantFormatID(value), nil
}

func incusMaterializationIDValue(row map[string]any, column string) (catalog.IncusMaterializationID, error) {
	value, err := stringValue(row, column)
	if err != nil {
		return "", err
	}

	return catalog.IncusMaterializationID(value), nil
}

func materializedAliasName(releaseName string, alias string) string {
	return path.Join(releaseName, alias)
}
