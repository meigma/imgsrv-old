package rqlite

import (
	"context"
	"fmt"
	"slices"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const imageVersionSelectColumns = `
	image_versions.id AS id,
	image_versions.name AS name,
	image_versions.version AS version,
	image_versions.architecture AS architecture,
	image_versions.simplestreams_architecture AS simplestreams_architecture,
	image_versions.variant AS variant,
	image_versions.os AS os,
	image_versions.release AS release,
	image_versions.release_title AS release_title,
	image_versions.description AS description,
	image_versions.image_type AS image_type,
	image_versions.simplestreams_serial AS simplestreams_serial,
	image_versions.simplestreams_product_key AS simplestreams_product_key,
	image_versions.incus_fingerprint AS incus_fingerprint,
	image_versions.published_at AS published_at,
	image_versions.tombstoned_at AS tombstoned_at,
	image_versions.tombstone_reason AS tombstone_reason,
	image_versions.created_at AS created_at,
	image_versions.updated_at AS updated_at
`

// GetImageVersion returns an image version by ID.
func (store *Store) GetImageVersion(ctx context.Context, id catalog.ImageID) (catalog.ImageVersion, error) {
	if err := id.Validate(); err != nil {
		return catalog.ImageVersion{}, err
	}

	return store.getImageVersion(ctx, "image_versions.id = ?", id)
}

// GetImageVersionByIdentity returns an image version by immutable identity.
func (store *Store) GetImageVersionByIdentity(
	ctx context.Context,
	identity catalog.Identity,
) (catalog.ImageVersion, error) {
	if err := identity.Validate(); err != nil {
		return catalog.ImageVersion{}, err
	}

	return store.getImageVersion(ctx, `
		image_versions.name = ?
		AND image_versions.version = ?
		AND image_versions.architecture = ?
		AND image_versions.variant = ?
	`, identity.Name, identity.Version, identity.Architecture, identity.Variant)
}

func (store *Store) getImageVersion(
	ctx context.Context,
	predicate string,
	args ...any,
) (catalog.ImageVersion, error) {
	rows, err := store.client.query(ctx, `
		SELECT
			`+imageVersionSelectColumns+`,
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
		WHERE `+predicate+`
		ORDER BY image_artifacts.artifact_type, aliases.alias
	`, args...)
	if err != nil {
		return catalog.ImageVersion{}, fmt.Errorf("get image version: %w", err)
	}
	if len(rows) == 0 {
		return catalog.ImageVersion{}, fmt.Errorf("%w: image version", catalog.ErrNotFound)
	}

	image, err := scanImageVersion(rows[0])
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	artifacts, aliases, err := scanImageCollections(rows)
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	image.Artifacts = artifacts
	image.Aliases = aliases

	return image, nil
}

func scanImageCollections(rows []map[string]any) ([]catalog.ImageArtifact, []catalog.Alias, error) {
	artifactByType := make(map[catalog.ArtifactType]catalog.ImageArtifact)
	aliasByName := make(map[string]catalog.Alias)
	var artifactOrder []catalog.ArtifactType
	var aliasOrder []string
	for _, row := range rows {
		if row["artifact_type"] != nil {
			artifact, err := scanImageArtifact(row)
			if err != nil {
				return nil, nil, err
			}
			if _, ok := artifactByType[artifact.Type]; !ok {
				artifactByType[artifact.Type] = artifact
				artifactOrder = append(artifactOrder, artifact.Type)
			}
		}
		if row["alias"] != nil {
			alias, err := scanProjectionAlias(row)
			if err != nil {
				return nil, nil, err
			}
			if _, ok := aliasByName[alias.Name]; !ok {
				aliasByName[alias.Name] = alias
				aliasOrder = append(aliasOrder, alias.Name)
			}
		}
	}
	slices.Sort(artifactOrder)
	slices.Sort(aliasOrder)
	artifacts := make([]catalog.ImageArtifact, 0, len(artifactOrder))
	for _, artifactType := range artifactOrder {
		artifacts = append(artifacts, artifactByType[artifactType])
	}
	aliases := make([]catalog.Alias, 0, len(aliasOrder))
	for _, aliasName := range aliasOrder {
		aliases = append(aliases, aliasByName[aliasName])
	}

	return artifacts, aliases, nil
}

//nolint:gocognit // Scanning every persisted field explicitly keeps column mapping auditable.
func scanImageVersion(row map[string]any) (catalog.ImageVersion, error) {
	var image catalog.ImageVersion
	var err error

	if image.ID, err = imageIDValue(row, "id"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.Identity.Name, err = stringValue(row, "name"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.Identity.Version, err = stringValue(row, "version"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.Identity.Architecture, err = stringValue(row, "architecture"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.SimplestreamsArchitecture, err = stringValue(row, "simplestreams_architecture"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.Identity.Variant, err = stringValue(row, "variant"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.OS, err = optionalStringValue(row, "os"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.Release, err = optionalStringValue(row, "release"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.ReleaseTitle, err = optionalStringValue(row, "release_title"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.Description, err = optionalStringValue(row, "description"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.ImageType, err = stringValue(row, "image_type"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.SimplestreamsSerial, err = stringValue(row, "simplestreams_serial"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.SimplestreamsProductKey, err = stringValue(row, "simplestreams_product_key"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.IncusFingerprint, err = stringValue(row, "incus_fingerprint"); err != nil {
		return catalog.ImageVersion{}, err
	}
	publishedAt, err := stringValue(row, "published_at")
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.PublishedAt, err = parseTimestamp(publishedAt); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.TombstonedAt, err = optionalTimestampValue(row, "tombstoned_at"); err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.TombstoneReason, err = optionalStringValue(row, "tombstone_reason"); err != nil {
		return catalog.ImageVersion{}, err
	}
	createdAt, err := stringValue(row, "created_at")
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.CreatedAt, err = parseTimestamp(createdAt); err != nil {
		return catalog.ImageVersion{}, err
	}
	updatedAt, err := stringValue(row, "updated_at")
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	if image.UpdatedAt, err = parseTimestamp(updatedAt); err != nil {
		return catalog.ImageVersion{}, err
	}

	return image, nil
}

func scanImageArtifact(row map[string]any) (catalog.ImageArtifact, error) {
	var artifact catalog.ImageArtifact
	var err error

	artifactType, err := stringValue(row, "artifact_type")
	if err != nil {
		return catalog.ImageArtifact{}, err
	}
	artifact.Type = catalog.ArtifactType(artifactType)
	blobDigest, err := stringValue(row, "blob_digest")
	if err != nil {
		return catalog.ImageArtifact{}, err
	}
	artifact.BlobDigest, err = cas.ParseSHA256Digest(blobDigest)
	if err != nil {
		return catalog.ImageArtifact{}, fmt.Errorf("parse blob digest: %w", err)
	}
	sourceSHA256, err := stringValue(row, "source_sha256")
	if err != nil {
		return catalog.ImageArtifact{}, err
	}
	artifact.SourceSHA256, err = cas.ParseSHA256Digest(sourceSHA256)
	if err != nil {
		return catalog.ImageArtifact{}, fmt.Errorf("parse source digest: %w", err)
	}
	if artifact.SizeBytes, err = int64Value(row, "size_bytes"); err != nil {
		return catalog.ImageArtifact{}, err
	}
	if artifact.CASPath, err = stringValue(row, "cas_path"); err != nil {
		return catalog.ImageArtifact{}, err
	}
	if artifact.SimplestreamsItemName, err = stringValue(row, "simplestreams_item_name"); err != nil {
		return catalog.ImageArtifact{}, err
	}
	if artifact.SimplestreamsFType, err = stringValue(row, "simplestreams_ftype"); err != nil {
		return catalog.ImageArtifact{}, err
	}

	return artifact, nil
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
	if alias.ImageID, err = imageIDValue(row, "image_version_id"); err != nil {
		return catalog.Alias{}, err
	}

	return alias, nil
}

func imageIDValue(row map[string]any, column string) (catalog.ImageID, error) {
	value, err := stringValue(row, column)
	if err != nil {
		return "", err
	}

	return catalog.ImageID(value), nil
}
