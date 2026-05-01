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
	// Keep variants, artifacts, aliases, and tombstone visibility in one rqlite
	// read so the projection reflects a single committed catalog state.
	rows, err := store.client.queryWeak(ctx, `
		SELECT
			`+imageVariantSelectColumns+`,
			image_variant_artifacts.artifact_type AS artifact_type,
			image_variant_artifacts.blob_digest AS blob_digest,
			image_variant_artifacts.source_sha256 AS source_sha256,
			cas_blobs.size_bytes AS size_bytes,
			cas_blobs.cas_path AS cas_path,
			image_variant_artifacts.simplestreams_item_name AS simplestreams_item_name,
			image_variant_artifacts.simplestreams_ftype AS simplestreams_ftype,
			aliases.alias AS alias,
			aliases.alias_type AS alias_type,
			aliases.release_id AS alias_release_id,
			aliases.release_version_id AS alias_release_version_id
		FROM image_variants
		JOIN release_versions ON release_versions.id = image_variants.release_version_id
		JOIN releases ON releases.id = release_versions.release_id
		LEFT JOIN image_variant_artifacts
			ON image_variant_artifacts.image_variant_id = image_variants.id
		LEFT JOIN cas_blobs
			ON cas_blobs.algorithm = image_variant_artifacts.blob_algorithm
			AND cas_blobs.digest = image_variant_artifacts.blob_digest
		LEFT JOIN (
			SELECT
				active_variants.release_version_id,
				active_variants.simplestreams_architecture,
				active_variants.image_type,
				COUNT(*) AS variant_count
			FROM image_variants AS active_variants
			JOIN release_versions AS active_versions
				ON active_versions.id = active_variants.release_version_id
			WHERE active_variants.tombstoned_at IS NULL
				AND active_versions.tombstoned_at IS NULL
			GROUP BY
				active_variants.release_version_id,
				active_variants.simplestreams_architecture,
				active_variants.image_type
		) AS alias_visibility
			ON alias_visibility.release_version_id = image_variants.release_version_id
			AND alias_visibility.simplestreams_architecture = image_variants.simplestreams_architecture
			AND alias_visibility.image_type = image_variants.image_type
		LEFT JOIN aliases
			ON aliases.release_id = releases.id
			AND aliases.release_version_id = release_versions.id
			AND alias_visibility.variant_count = 1
		WHERE image_variants.tombstoned_at IS NULL
			AND release_versions.tombstoned_at IS NULL
		ORDER BY
			releases.name,
			release_versions.version,
			image_variants.os,
			image_variants.architecture,
			image_variants.variant,
			image_variant_artifacts.artifact_type,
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

	projectionsByID := make(map[catalog.ImageVariantID]*projectionAccumulator)
	var variantOrder []catalog.ImageVariantID
	for _, row := range rows {
		variantID, err := imageVariantIDValue(row, "id")
		if err != nil {
			return nil, err
		}
		accumulator, ok := projectionsByID[variantID]
		if !ok {
			variant, _, err := scanImageVariant(row)
			if err != nil {
				return nil, err
			}
			accumulator = &projectionAccumulator{
				projection: catalog.ProjectionImage{
					Image: variant,
				},
				artifactByType: make(map[catalog.ArtifactType]catalog.ImageArtifact),
				aliasByName:    make(map[string]catalog.Alias),
			}
			projectionsByID[variantID] = accumulator
			variantOrder = append(variantOrder, variantID)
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
			alias, err := scanProjectionAlias(row, accumulator.projection.Image.Identity.ReleaseName)
			if err != nil {
				return nil, err
			}
			if _, ok := accumulator.aliasByName[alias.Name]; !ok {
				accumulator.aliasByName[alias.Name] = alias
				accumulator.aliasOrdered = append(accumulator.aliasOrdered, alias.Name)
			}
		}
	}

	projections := make([]catalog.ProjectionImage, 0, len(variantOrder))
	for _, variantID := range variantOrder {
		accumulator := projectionsByID[variantID]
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

func scanProjectionAlias(row map[string]any, releaseName string) (catalog.Alias, error) {
	aliasRow := map[string]any{
		"alias":              row["alias"],
		"alias_type":         row["alias_type"],
		"release_id":         row["alias_release_id"],
		"release_version_id": row["alias_release_version_id"],
	}

	alias, err := scanAlias(aliasRow)
	if err != nil {
		return catalog.Alias{}, err
	}
	alias.Name = materializedAliasName(releaseName, alias.Name)

	return alias, nil
}
