package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const imageVersionColumns = `
	id, name, version, architecture, simplestreams_architecture, variant,
	os, release, release_title, description, image_type, simplestreams_serial,
	simplestreams_product_key, incus_fingerprint, published_at, tombstoned_at,
	tombstone_reason, created_at, updated_at
`

// GetImageVersion returns an image version by ID.
func (store *Store) GetImageVersion(ctx context.Context, id catalog.ImageID) (catalog.ImageVersion, error) {
	if err := id.Validate(); err != nil {
		return catalog.ImageVersion{}, err
	}

	return getImageVersion(ctx, store.db, "image_versions.id = ?", id)
}

// GetImageVersionByIdentity returns an image version by immutable identity.
func (store *Store) GetImageVersionByIdentity(
	ctx context.Context,
	identity catalog.Identity,
) (catalog.ImageVersion, error) {
	if err := identity.Validate(); err != nil {
		return catalog.ImageVersion{}, err
	}

	return getImageVersion(ctx, store.db, `
		image_versions.name = ?
		AND image_versions.version = ?
		AND image_versions.architecture = ?
		AND image_versions.variant = ?
	`, identity.Name, identity.Version, identity.Architecture, identity.Variant)
}

func getImageVersion(ctx context.Context, q queryer, predicate string, args ...any) (catalog.ImageVersion, error) {
	query := `SELECT ` + imageVersionColumns + ` FROM image_versions WHERE ` + predicate
	row := q.QueryRowContext(ctx, query, args...)

	image, err := scanImageVersion(row)
	if err != nil {
		return catalog.ImageVersion{}, mapNotFound(err, "image version")
	}

	artifacts, err := listImageArtifacts(ctx, q, image.ID)
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	image.Artifacts = artifacts

	aliases, err := listAliasesForImage(ctx, q, image.ID)
	if err != nil {
		return catalog.ImageVersion{}, err
	}
	image.Aliases = aliases

	return image, nil
}

func scanImageVersion(scanner rowScanner) (catalog.ImageVersion, error) {
	var image catalog.ImageVersion
	var osValue sql.NullString
	var release sql.NullString
	var releaseTitle sql.NullString
	var description sql.NullString
	var publishedAt string
	var tombstonedAt sql.NullString
	var tombstoneReason sql.NullString
	var createdAt string
	var updatedAt string

	err := scanner.Scan(
		&image.ID,
		&image.Identity.Name,
		&image.Identity.Version,
		&image.Identity.Architecture,
		&image.SimplestreamsArchitecture,
		&image.Identity.Variant,
		&osValue,
		&release,
		&releaseTitle,
		&description,
		&image.ImageType,
		&image.SimplestreamsSerial,
		&image.SimplestreamsProductKey,
		&image.IncusFingerprint,
		&publishedAt,
		&tombstonedAt,
		&tombstoneReason,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return catalog.ImageVersion{}, err
	}

	var parseErr error
	image.OS = emptyWhenNull(osValue)
	image.Release = emptyWhenNull(release)
	image.ReleaseTitle = emptyWhenNull(releaseTitle)
	image.Description = emptyWhenNull(description)
	image.TombstoneReason = emptyWhenNull(tombstoneReason)
	image.PublishedAt, parseErr = parseTimestamp(publishedAt)
	if parseErr != nil {
		return catalog.ImageVersion{}, parseErr
	}
	parsedTombstonedAt, ok, parseErr := parseOptionalTimestamp(tombstonedAt)
	if parseErr != nil {
		return catalog.ImageVersion{}, parseErr
	}
	if ok {
		image.TombstonedAt = &parsedTombstonedAt
	}
	image.CreatedAt, parseErr = parseTimestamp(createdAt)
	if parseErr != nil {
		return catalog.ImageVersion{}, parseErr
	}
	image.UpdatedAt, parseErr = parseTimestamp(updatedAt)
	if parseErr != nil {
		return catalog.ImageVersion{}, parseErr
	}

	return image, nil
}

func listImageArtifacts(ctx context.Context, q queryer, imageID catalog.ImageID) ([]catalog.ImageArtifact, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT
			image_artifacts.artifact_type,
			image_artifacts.blob_digest,
			image_artifacts.source_sha256,
			cas_blobs.size_bytes,
			cas_blobs.cas_path,
			image_artifacts.simplestreams_item_name,
			image_artifacts.simplestreams_ftype
		FROM image_artifacts
		JOIN cas_blobs
			ON cas_blobs.algorithm = image_artifacts.blob_algorithm
			AND cas_blobs.digest = image_artifacts.blob_digest
		WHERE image_artifacts.image_version_id = ?
		ORDER BY image_artifacts.artifact_type
	`, imageID)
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
