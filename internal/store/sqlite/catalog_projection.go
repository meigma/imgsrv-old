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
	rows, err := q.QueryContext(ctx, imageVariantSelect+`
		WHERE image_variants.tombstoned_at IS NULL
			AND release_versions.tombstoned_at IS NULL
		ORDER BY releases.name, release_versions.version, image_variants.os,
			image_variants.architecture, image_variants.variant
	`)
	if err != nil {
		return nil, fmt.Errorf("list projection images: %w", err)
	}
	defer rows.Close()

	type releaseVariant struct {
		releaseID catalog.ReleaseID
		variant   catalog.ImageVariant
	}

	var variants []releaseVariant
	for rows.Next() {
		variant, releaseID, err := scanImageVariant(rows)
		if err != nil {
			return nil, err
		}
		variants = append(variants, releaseVariant{releaseID: releaseID, variant: variant})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list projection images: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close projection image rows: %w", err)
	}

	projections := make([]catalog.ProjectionImage, 0, len(variants))
	for _, item := range variants {
		artifacts, err := listImageArtifacts(ctx, q, item.variant.ID)
		if err != nil {
			return nil, err
		}
		aliases, err := listProjectionAliasesForVariant(ctx, q, item.releaseID, item.variant)
		if err != nil {
			return nil, err
		}
		projections = append(projections, catalog.ProjectionImage{
			Image:     item.variant,
			Artifacts: artifacts,
			Aliases:   aliases,
		})
	}

	return projections, nil
}
