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
		SELECT `+imageVersionColumns+`
		FROM image_versions
		WHERE tombstoned_at IS NULL
		ORDER BY name, version, architecture, variant
	`)
	if err != nil {
		return nil, fmt.Errorf("list projection images: %w", err)
	}
	defer rows.Close()

	var projections []catalog.ProjectionImage
	for rows.Next() {
		image, err := scanImageVersion(rows)
		if err != nil {
			return nil, err
		}
		projections = append(projections, catalog.ProjectionImage{
			Image: image,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list projection images: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close projection image rows: %w", err)
	}
	for index := range projections {
		artifacts, err := listImageArtifacts(ctx, q, projections[index].Image.ID)
		if err != nil {
			return nil, err
		}
		aliases, err := listAliasesForImage(ctx, q, projections[index].Image.ID)
		if err != nil {
			return nil, err
		}
		projections[index].Artifacts = artifacts
		projections[index].Aliases = aliases
	}

	return projections, nil
}
