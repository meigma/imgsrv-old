package rqlite

import (
	"context"
	"fmt"

	"github.com/meigma/imgsrv/internal/catalog"
)

// ListPublishedProjectionImages returns the committed catalog read model for simplestreams generation.
//
//nolint:funlen // A single joined read keeps rqlite projection rows snapshot-consistent.
func (store *Store) ListPublishedProjectionImages(ctx context.Context) ([]catalog.ProjectionImage, error) {
	rows, err := store.client.queryWeak(ctx, `
		WITH active_projection AS (
			SELECT
				releases.id AS release_id,
				releases.name AS release_name,
				release_versions.id AS release_version_id,
				release_versions.version AS version,
				image_variants.id AS image_id,
				image_variants.os AS os,
				image_variants.os_release AS os_release,
				image_variants.architecture AS architecture,
				image_variants.variant AS variant,
				image_variants.description AS description,
				image_variants.published_at AS image_published_at,
				image_variants.tombstoned_at AS image_tombstoned_at,
				image_variants.tombstone_reason AS image_tombstone_reason,
				image_variants.created_at AS image_created_at,
				image_variants.updated_at AS image_updated_at,
				image_variant_formats.id AS format_id,
				image_variant_formats.image_variant_id AS format_image_variant_id,
				image_variant_formats.format AS image_format,
				image_variant_formats.blob_digest AS format_blob_digest,
				image_variant_formats.source_sha256 AS format_source_sha256,
				image_variant_formats.source_filename AS format_source_filename,
				format_blobs.size_bytes AS format_size_bytes,
				format_blobs.cas_path AS format_cas_path,
				image_variant_formats.published_at AS format_published_at,
				image_variant_formats.tombstoned_at AS format_tombstoned_at,
				image_variant_formats.tombstone_reason AS format_tombstone_reason,
				image_variant_formats.created_at AS format_created_at,
				image_variant_formats.updated_at AS format_updated_at,
				incus_image_materializations.id AS materialization_id,
				incus_image_materializations.image_format_id AS materialization_image_format_id,
				incus_image_materializations.metadata_blob_digest AS materialization_metadata_blob_digest,
				incus_image_materializations.metadata_source_sha256 AS materialization_metadata_source_sha256,
				metadata_blobs.size_bytes AS materialization_metadata_size_bytes,
				metadata_blobs.cas_path AS materialization_metadata_cas_path,
				incus_image_materializations.simplestreams_architecture AS materialization_simplestreams_architecture,
				incus_image_materializations.simplestreams_serial AS materialization_simplestreams_serial,
				incus_image_materializations.simplestreams_product_key AS materialization_simplestreams_product_key,
				incus_image_materializations.incus_fingerprint AS materialization_incus_fingerprint,
				incus_image_materializations.published_at AS materialization_published_at,
				incus_image_materializations.tombstoned_at AS materialization_tombstoned_at,
				incus_image_materializations.tombstone_reason AS materialization_tombstone_reason,
				incus_image_materializations.created_at AS materialization_created_at,
				incus_image_materializations.updated_at AS materialization_updated_at
			FROM incus_image_materializations
			JOIN image_variant_formats
				ON image_variant_formats.id = incus_image_materializations.image_format_id
			JOIN image_variants
				ON image_variants.id = image_variant_formats.image_variant_id
			JOIN release_versions
				ON release_versions.id = image_variants.release_version_id
			JOIN releases
				ON releases.id = release_versions.release_id
			JOIN cas_blobs AS format_blobs
				ON format_blobs.algorithm = image_variant_formats.blob_algorithm
				AND format_blobs.digest = image_variant_formats.blob_digest
			JOIN cas_blobs AS metadata_blobs
				ON metadata_blobs.algorithm = incus_image_materializations.metadata_blob_algorithm
				AND metadata_blobs.digest = incus_image_materializations.metadata_blob_digest
			WHERE image_variant_formats.format = ?
				AND image_variants.tombstoned_at IS NULL
				AND image_variant_formats.tombstoned_at IS NULL
				AND incus_image_materializations.tombstoned_at IS NULL
				AND release_versions.tombstoned_at IS NULL
		),
		alias_visibility AS (
			SELECT
				release_version_id,
				materialization_simplestreams_architecture,
				COUNT(*) AS materialization_count
			FROM active_projection
			GROUP BY release_version_id, materialization_simplestreams_architecture
		)
		SELECT
			active_projection.release_id AS release_id,
			active_projection.release_name AS release_name,
			active_projection.release_version_id AS release_version_id,
			active_projection.version AS version,
			active_projection.image_id AS image_id,
			active_projection.os AS os,
			active_projection.os_release AS os_release,
			active_projection.architecture AS architecture,
			active_projection.variant AS variant,
			active_projection.description AS description,
			active_projection.image_published_at AS image_published_at,
			active_projection.image_tombstoned_at AS image_tombstoned_at,
			active_projection.image_tombstone_reason AS image_tombstone_reason,
			active_projection.image_created_at AS image_created_at,
			active_projection.image_updated_at AS image_updated_at,
			active_projection.format_id AS format_id,
			active_projection.format_image_variant_id AS format_image_variant_id,
			active_projection.image_format AS image_format,
			active_projection.format_blob_digest AS format_blob_digest,
			active_projection.format_source_sha256 AS format_source_sha256,
			active_projection.format_source_filename AS format_source_filename,
			active_projection.format_size_bytes AS format_size_bytes,
			active_projection.format_cas_path AS format_cas_path,
			active_projection.format_published_at AS format_published_at,
			active_projection.format_tombstoned_at AS format_tombstoned_at,
			active_projection.format_tombstone_reason AS format_tombstone_reason,
			active_projection.format_created_at AS format_created_at,
			active_projection.format_updated_at AS format_updated_at,
			active_projection.materialization_id AS materialization_id,
			active_projection.materialization_image_format_id AS materialization_image_format_id,
			active_projection.materialization_metadata_blob_digest AS materialization_metadata_blob_digest,
			active_projection.materialization_metadata_source_sha256 AS materialization_metadata_source_sha256,
			active_projection.materialization_metadata_size_bytes AS materialization_metadata_size_bytes,
			active_projection.materialization_metadata_cas_path AS materialization_metadata_cas_path,
			active_projection.materialization_simplestreams_architecture AS materialization_simplestreams_architecture,
			active_projection.materialization_simplestreams_serial AS materialization_simplestreams_serial,
			active_projection.materialization_simplestreams_product_key AS materialization_simplestreams_product_key,
			active_projection.materialization_incus_fingerprint AS materialization_incus_fingerprint,
			active_projection.materialization_published_at AS materialization_published_at,
			active_projection.materialization_tombstoned_at AS materialization_tombstoned_at,
			active_projection.materialization_tombstone_reason AS materialization_tombstone_reason,
			active_projection.materialization_created_at AS materialization_created_at,
			active_projection.materialization_updated_at AS materialization_updated_at,
			aliases.alias AS projection_alias,
			aliases.alias_type AS projection_alias_type,
			aliases.release_id AS projection_alias_release_id,
			aliases.release_version_id AS projection_alias_release_version_id
		FROM active_projection
		JOIN alias_visibility
			ON alias_visibility.release_version_id = active_projection.release_version_id
			AND alias_visibility.materialization_simplestreams_architecture =
				active_projection.materialization_simplestreams_architecture
		LEFT JOIN aliases
			ON aliases.release_id = active_projection.release_id
			AND aliases.release_version_id = active_projection.release_version_id
			AND alias_visibility.materialization_count = 1
		ORDER BY
			active_projection.release_name,
			active_projection.version,
			active_projection.os,
			active_projection.architecture,
			active_projection.variant,
			aliases.alias
	`, catalog.ImageFormatQCOW2)
	if err != nil {
		return nil, fmt.Errorf("list projection images: %w", err)
	}

	type projectionAccumulator struct {
		projection catalog.ProjectionImage
		aliasSeen  map[string]struct{}
	}

	projectionByMaterialization := make(map[catalog.IncusMaterializationID]int)
	accumulators := make([]projectionAccumulator, 0, len(rows))
	for _, row := range rows {
		variant, _, err := scanImageVariant(projectionVariantRow(row))
		if err != nil {
			return nil, fmt.Errorf("scan projection image variant: %w", err)
		}
		format, err := scanImageFormat(projectionFormatRow(row))
		if err != nil {
			return nil, fmt.Errorf("scan projection image format: %w", err)
		}
		materialization, err := scanIncusMaterialization(projectionMaterializationRow(row))
		if err != nil {
			return nil, fmt.Errorf("scan projection incus materialization: %w", err)
		}
		variant.Formats = []catalog.ImageVariantFormat{format}
		variant.IncusMaterializations = []catalog.IncusMaterialization{materialization}

		index, ok := projectionByMaterialization[materialization.ID]
		if !ok {
			index = len(accumulators)
			projectionByMaterialization[materialization.ID] = index
			accumulators = append(accumulators, projectionAccumulator{
				projection: catalog.ProjectionImage{
					Image:                variant,
					Format:               format,
					IncusMaterialization: materialization,
				},
				aliasSeen: make(map[string]struct{}),
			})
		}

		alias, ok, err := scanProjectionAlias(row, variant.Identity.ReleaseName)
		if err != nil {
			return nil, err
		}
		if ok {
			if _, seen := accumulators[index].aliasSeen[alias.Name]; !seen {
				accumulators[index].aliasSeen[alias.Name] = struct{}{}
				accumulators[index].projection.Aliases = append(accumulators[index].projection.Aliases, alias)
			}
		}
	}

	projections := make([]catalog.ProjectionImage, 0, len(accumulators))
	for _, accumulator := range accumulators {
		projections = append(projections, accumulator.projection)
	}

	return projections, nil
}

func projectionVariantRow(row map[string]any) map[string]any {
	return map[string]any{
		"id":                 row["image_id"],
		"release_id":         row["release_id"],
		"release_name":       row["release_name"],
		"release_version_id": row["release_version_id"],
		"version":            row["version"],
		"os":                 row["os"],
		"os_release":         row["os_release"],
		"architecture":       row["architecture"],
		"variant":            row["variant"],
		"description":        row["description"],
		"published_at":       row["image_published_at"],
		"tombstoned_at":      row["image_tombstoned_at"],
		"tombstone_reason":   row["image_tombstone_reason"],
		"created_at":         row["image_created_at"],
		"updated_at":         row["image_updated_at"],
	}
}

func projectionFormatRow(row map[string]any) map[string]any {
	return map[string]any{
		"id":               row["format_id"],
		"image_variant_id": row["format_image_variant_id"],
		"format":           row["image_format"],
		"blob_digest":      row["format_blob_digest"],
		"source_sha256":    row["format_source_sha256"],
		"source_filename":  row["format_source_filename"],
		"size_bytes":       row["format_size_bytes"],
		"cas_path":         row["format_cas_path"],
		"published_at":     row["format_published_at"],
		"tombstoned_at":    row["format_tombstoned_at"],
		"tombstone_reason": row["format_tombstone_reason"],
		"created_at":       row["format_created_at"],
		"updated_at":       row["format_updated_at"],
	}
}

func projectionMaterializationRow(row map[string]any) map[string]any {
	return map[string]any{
		"id":                         row["materialization_id"],
		"image_format_id":            row["materialization_image_format_id"],
		"metadata_blob_digest":       row["materialization_metadata_blob_digest"],
		"metadata_source_sha256":     row["materialization_metadata_source_sha256"],
		"metadata_size_bytes":        row["materialization_metadata_size_bytes"],
		"metadata_cas_path":          row["materialization_metadata_cas_path"],
		"simplestreams_architecture": row["materialization_simplestreams_architecture"],
		"simplestreams_serial":       row["materialization_simplestreams_serial"],
		"simplestreams_product_key":  row["materialization_simplestreams_product_key"],
		"incus_fingerprint":          row["materialization_incus_fingerprint"],
		"published_at":               row["materialization_published_at"],
		"tombstoned_at":              row["materialization_tombstoned_at"],
		"tombstone_reason":           row["materialization_tombstone_reason"],
		"created_at":                 row["materialization_created_at"],
		"updated_at":                 row["materialization_updated_at"],
	}
}

func scanProjectionAlias(row map[string]any, releaseName string) (catalog.Alias, bool, error) {
	if value, ok := row["projection_alias"]; !ok || value == nil {
		return catalog.Alias{}, false, nil
	}

	alias, err := scanAlias(map[string]any{
		"alias":              row["projection_alias"],
		"alias_type":         row["projection_alias_type"],
		"release_id":         row["projection_alias_release_id"],
		"release_version_id": row["projection_alias_release_version_id"],
	})
	if err != nil {
		return catalog.Alias{}, false, err
	}
	alias.Name = materializedAliasName(releaseName, alias.Name)

	return alias, true, nil
}
