package rqlite

import (
	"context"
	"fmt"
	"slices"

	"github.com/meigma/imgsrv/internal/catalog"
)

// ListPublishedProjectionImages returns the committed catalog read model for simplestreams generation.
//
//nolint:funlen,gocognit // Projection assembly deduplicates a flat join result across two child collections.
func (store *Store) ListPublishedProjectionImages(ctx context.Context) ([]catalog.ProjectionImage, error) {
	rows, err := store.client.queryWeak(ctx, `
		SELECT
			image_versions.id,
			image_versions.name,
			image_versions.version,
			image_versions.architecture,
			image_versions.simplestreams_architecture,
			image_versions.variant,
			image_versions.os,
			image_versions.release,
			image_versions.release_title,
			image_versions.description,
			image_versions.image_type,
			image_versions.simplestreams_serial,
			image_versions.simplestreams_product_key,
			image_versions.incus_fingerprint,
			image_versions.published_at,
			image_versions.tombstoned_at,
			image_versions.tombstone_reason,
			image_versions.created_at,
			image_versions.updated_at,
			image_artifacts.artifact_type AS artifact_type,
			image_artifacts.blob_digest AS blob_digest,
			image_artifacts.source_sha256 AS source_sha256,
			cas_blobs.size_bytes AS size_bytes,
			cas_blobs.cas_path AS cas_path,
			image_artifacts.simplestreams_item_name AS simplestreams_item_name,
			image_artifacts.simplestreams_ftype AS simplestreams_ftype,
			aliases.alias AS alias,
			aliases.alias_type AS alias_type,
			aliases.image_version_id AS alias_image_version_id
		FROM image_versions
		LEFT JOIN image_artifacts
			ON image_artifacts.image_version_id = image_versions.id
		LEFT JOIN cas_blobs
			ON cas_blobs.algorithm = image_artifacts.blob_algorithm
			AND cas_blobs.digest = image_artifacts.blob_digest
		LEFT JOIN aliases
			ON aliases.image_version_id = image_versions.id
		WHERE image_versions.tombstoned_at IS NULL
		ORDER BY
			image_versions.name,
			image_versions.version,
			image_versions.architecture,
			image_versions.variant,
			image_artifacts.artifact_type,
			aliases.alias
	`)
	if err != nil {
		return nil, fmt.Errorf("list projection images: %w", err)
	}

	type projectionAccumulator struct {
		projection      catalog.ProjectionImage
		artifactByType  map[catalog.ArtifactType]catalog.ImageArtifact
		aliasByName     map[string]catalog.Alias
		artifactOrdered []catalog.ArtifactType
		aliasOrdered    []string
	}

	projectionsByID := make(map[catalog.ImageID]*projectionAccumulator)
	var imageOrder []catalog.ImageID
	for _, row := range rows {
		imageID, err := imageIDValue(row, "id")
		if err != nil {
			return nil, err
		}
		accumulator, ok := projectionsByID[imageID]
		if !ok {
			image, err := scanImageVersion(row)
			if err != nil {
				return nil, err
			}
			accumulator = &projectionAccumulator{
				projection: catalog.ProjectionImage{
					Image: image,
				},
				artifactByType: make(map[catalog.ArtifactType]catalog.ImageArtifact),
				aliasByName:    make(map[string]catalog.Alias),
			}
			projectionsByID[imageID] = accumulator
			imageOrder = append(imageOrder, imageID)
		}

		if row["artifact_type"] != nil {
			artifact, err := scanImageArtifact(row)
			if err != nil {
				return nil, err
			}
			if _, ok := accumulator.artifactByType[artifact.Type]; !ok {
				accumulator.artifactByType[artifact.Type] = artifact
				accumulator.artifactOrdered = append(accumulator.artifactOrdered, artifact.Type)
			}
		}
		if row["alias"] != nil {
			alias, err := scanProjectionAlias(row)
			if err != nil {
				return nil, err
			}
			if _, ok := accumulator.aliasByName[alias.Name]; !ok {
				accumulator.aliasByName[alias.Name] = alias
				accumulator.aliasOrdered = append(accumulator.aliasOrdered, alias.Name)
			}
		}
	}

	projections := make([]catalog.ProjectionImage, 0, len(imageOrder))
	for _, imageID := range imageOrder {
		accumulator := projectionsByID[imageID]
		slices.Sort(accumulator.artifactOrdered)
		slices.Sort(accumulator.aliasOrdered)
		for _, artifactType := range accumulator.artifactOrdered {
			accumulator.projection.Artifacts = append(
				accumulator.projection.Artifacts,
				accumulator.artifactByType[artifactType],
			)
		}
		for _, aliasName := range accumulator.aliasOrdered {
			accumulator.projection.Aliases = append(
				accumulator.projection.Aliases,
				accumulator.aliasByName[aliasName],
			)
		}
		projections = append(projections, accumulator.projection)
	}

	return projections, nil
}

func scanProjectionAlias(row map[string]any) (catalog.Alias, error) {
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
	if alias.ImageID, err = imageIDValue(row, "alias_image_version_id"); err != nil {
		return catalog.Alias{}, err
	}

	return alias, nil
}
