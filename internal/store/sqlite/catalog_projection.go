package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/meigma/imgsrv/internal/catalog"
)

// ListPublishedProjectionImages returns the committed catalog read model for simplestreams generation.
func (store *Store) ListPublishedProjectionImages(ctx context.Context) ([]catalog.ProjectionImage, error) {
	var projections []catalog.ProjectionImage
	err := store.withReadTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		projections, txErr = listPublishedProjectionImages(ctx, tx)

		return txErr
	})
	if err != nil {
		return nil, err
	}

	return projections, nil
}

func listPublishedProjectionImages(ctx context.Context, q queryer) ([]catalog.ProjectionImage, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT
			releases.id,
			image_variants.id,
			image_variant_formats.id,
			incus_image_materializations.id
		FROM incus_image_materializations
		JOIN image_variant_formats
			ON image_variant_formats.id = incus_image_materializations.image_format_id
		JOIN image_variants
			ON image_variants.id = image_variant_formats.image_variant_id
		JOIN release_versions
			ON release_versions.id = image_variants.release_version_id
		JOIN releases
			ON releases.id = release_versions.release_id
		WHERE image_variant_formats.format = ?
			AND image_variants.tombstoned_at IS NULL
			AND image_variant_formats.tombstoned_at IS NULL
			AND incus_image_materializations.tombstoned_at IS NULL
			AND release_versions.tombstoned_at IS NULL
		ORDER BY releases.name, release_versions.version, image_variants.os,
			image_variants.architecture, image_variants.variant
	`, catalog.ImageFormatQCOW2)
	if err != nil {
		return nil, fmt.Errorf("list projection images: %w", err)
	}
	defer rows.Close()

	type activeMaterialization struct {
		releaseID         catalog.ReleaseID
		variantID         catalog.ImageVariantID
		formatID          catalog.ImageVariantFormatID
		materializationID catalog.IncusMaterializationID
	}

	var active []activeMaterialization
	for rows.Next() {
		var materialization activeMaterialization
		if err := rows.Scan(
			&materialization.releaseID,
			&materialization.variantID,
			&materialization.formatID,
			&materialization.materializationID,
		); err != nil {
			return nil, fmt.Errorf("scan projection image ids: %w", err)
		}
		active = append(active, materialization)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list projection images: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close projection image rows: %w", err)
	}

	projections := make([]catalog.ProjectionImage, 0, len(active))
	for _, item := range active {
		variant, err := getImageVariant(ctx, q, "image_variants.id = ?", item.variantID)
		if err != nil {
			return nil, err
		}
		format, ok := imageFormatByID(variant.Formats, item.formatID)
		if !ok {
			return nil, fmt.Errorf("projection image references missing format %q", item.formatID)
		}
		materialization, ok := incusMaterializationByID(
			variant.IncusMaterializations,
			item.materializationID,
		)
		if !ok {
			return nil, fmt.Errorf(
				"projection image references missing incus materialization %q",
				item.materializationID,
			)
		}
		aliases, err := listProjectionAliasesForVariant(ctx, q, item.releaseID, variant, materialization)
		if err != nil {
			return nil, err
		}
		variant.Formats = []catalog.ImageVariantFormat{format}
		variant.IncusMaterializations = []catalog.IncusMaterialization{materialization}
		variant.Aliases = nil
		projections = append(projections, catalog.ProjectionImage{
			Image:                variant,
			Format:               format,
			IncusMaterialization: materialization,
			Aliases:              aliases,
		})
	}

	return projections, nil
}

func imageFormatByID(
	formats []catalog.ImageVariantFormat,
	id catalog.ImageVariantFormatID,
) (catalog.ImageVariantFormat, bool) {
	for _, format := range formats {
		if format.ID == id {
			return format, true
		}
	}

	return catalog.ImageVariantFormat{}, false
}

func incusMaterializationByID(
	materializations []catalog.IncusMaterialization,
	id catalog.IncusMaterializationID,
) (catalog.IncusMaterialization, bool) {
	for _, materialization := range materializations {
		if materialization.ID == id {
			return materialization, true
		}
	}

	return catalog.IncusMaterialization{}, false
}
