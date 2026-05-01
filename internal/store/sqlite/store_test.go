package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/datadir"
)

const bootstrapApplicationID = int64(1229801299)

func TestOpenCreatesDatabaseAndAppliesMigrations(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	store, err := Open(ctx, Config{DataDir: dataDir})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	assert.FileExists(t, datadir.New(dataDir).DatabasePath())

	version, err := store.SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3), version)

	var applicationID int64
	require.NoError(t, store.db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&applicationID))
	assert.Equal(t, bootstrapApplicationID, applicationID)
}

func TestOpenAppliesCatalogSchema(t *testing.T) {
	store := openTestStore(t)

	expectedTables := []string{
		"alias_movements",
		"aliases",
		"cas_blobs",
		"image_variant_artifacts",
		"image_variants",
		"publication_job_artifacts",
		"publication_jobs",
		"release_versions",
		"releases",
	}
	for _, table := range expectedTables {
		t.Run("table "+table, func(t *testing.T) {
			assertSchemaObjectExists(t, store, "table", table)
		})
	}

	expectedIndexes := []string{
		"aliases_release_alias_unique_idx",
		"cas_blobs_path_unique_idx",
		"image_variant_artifacts_item_unique_idx",
		"image_variant_artifacts_type_unique_idx",
		"image_variants_identity_unique_idx",
		"image_variants_product_key_unique_idx",
		"publication_jobs_active_identity_unique_idx",
		"release_versions_identity_unique_idx",
		"releases_name_unique_idx",
	}
	for _, index := range expectedIndexes {
		t.Run("index "+index, func(t *testing.T) {
			assertSchemaObjectExists(t, store, "index", index)
		})
	}

	expectedTriggers := []string{
		"alias_movements_no_delete",
		"alias_movements_no_update",
		"aliases_guard_update",
		"aliases_no_delete",
		"cas_blobs_no_delete",
		"cas_blobs_no_update",
		"image_variant_artifacts_no_delete",
		"image_variant_artifacts_no_update",
		"image_variants_guard_update",
		"image_variants_no_delete",
		"publication_job_artifacts_no_delete",
		"publication_job_artifacts_no_terminal_insert",
		"publication_job_artifacts_no_update",
		"publication_jobs_no_terminal_update",
		"release_versions_guard_update",
		"release_versions_no_delete",
		"releases_guard_update",
		"releases_no_delete",
	}
	for _, trigger := range expectedTriggers {
		t.Run("trigger "+trigger, func(t *testing.T) {
			assertSchemaObjectExists(t, store, "trigger", trigger)
		})
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	firstStore, err := Open(ctx, Config{DataDir: dataDir})
	require.NoError(t, err)
	require.NoError(t, firstStore.Close())

	secondStore, err := Open(ctx, Config{DataDir: dataDir})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, secondStore.Close())
	})

	version, err := secondStore.SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3), version)
}

func TestOpenRejectsInvalidDataDir(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(dataDir, []byte("not a directory"), 0o600))

	store, err := Open(ctx, Config{DataDir: dataDir})

	require.Error(t, err)
	assert.Nil(t, store)
	assert.Contains(t, err.Error(), "prepare database directory")
}

func TestCatalogSchemaRejectsDuplicateVariantIdentityAfterTombstone(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	insertImageVariant(t, store, imageVariantFixture{
		ID:            "img_01",
		ProductKey:    "imgsvr:ubuntu-base:2026.04.30-1:amd64:default",
		Fingerprint:   "fingerprint-01",
		TombstonedAt:  "2026-04-30T10:30:00Z",
		TombstoneNote: "removed from test catalog",
	})

	_, err := store.db.ExecContext(ctx, `
		INSERT INTO image_variants (
			id, release_version_id, os, architecture, simplestreams_architecture, variant,
			image_type, simplestreams_serial, simplestreams_product_key, incus_fingerprint,
			published_at, created_at, updated_at
		)
		VALUES (
			'img_02', 'rv_20260430_1', 'ubuntu', 'x86_64', 'amd64', 'default',
			'virtual-machine', '20260430_1', 'imgsvr:duplicate', 'fingerprint-02',
			'2026-04-30T11:00:00Z', '2026-04-30T11:00:00Z', '2026-04-30T11:00:00Z'
		)
	`)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "constraint")
}

func TestCatalogSchemaCheckConstraints(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T, store *Store)
	}{
		{
			name: "invalid job state",
			run: func(t *testing.T, store *Store) {
				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO publication_jobs (
						id, state, release_name, version, os, architecture, variant, staging_path,
						publish_metadata_json, created_at, updated_at
					)
					VALUES (
						'job_invalid_state', 'waiting', 'ubuntu-base', '2026.04.30-1',
						'ubuntu', 'x86_64', 'default', 'staging/jobs/job_invalid_state',
						'{}', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid job artifact type",
			run: func(t *testing.T, store *Store) {
				insertPublicationJob(t, store, "job_invalid_artifact_type", "received")

				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO publication_job_artifacts (
						job_id, artifact_type, source_filename, staging_path, source_sha256, size_bytes
					)
					VALUES (
						'job_invalid_artifact_type', 'manifest', 'manifest.json',
						'staging/jobs/job_invalid_artifact_type/manifest.json',
						'sha256-source', 123
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid alias type",
			run: func(t *testing.T, store *Store) {
				insertImageVariant(t, store, imageVariantFixture{
					ID:          "img_invalid_alias_type",
					ProductKey:  "imgsvr:invalid-alias-type",
					Fingerprint: "fingerprint-invalid-alias-type",
				})

				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO aliases (id, release_id, alias, alias_type, release_version_id, created_at, updated_at)
					VALUES (
						'alias_invalid', 'rel_ubuntu_base', 'invalid', 'channel', 'rv_20260430_1',
						'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid blob algorithm",
			run: func(t *testing.T, store *Store) {
				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
					VALUES (
						'md5', 'digest-invalid-algorithm', 123,
						'cas/md5/digest-invalid-algorithm', '2026-04-30T10:00:00Z'
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid image type",
			run: func(t *testing.T, store *Store) {
				insertReleaseVersion(t, store, "rv_invalid_type", "2026.04.30-invalid")
				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO image_variants (
						id, release_version_id, os, architecture, simplestreams_architecture, variant,
						image_type, simplestreams_serial, simplestreams_product_key, incus_fingerprint,
						published_at, created_at, updated_at
					)
					VALUES (
						'img_invalid_type', 'rv_invalid_type', 'ubuntu', 'x86_64', 'amd64',
						'default', 'container', '20260430_invalid', 'imgsvr:invalid-type',
						'fingerprint-invalid-type', '2026-04-30T10:00:00Z',
						'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
					)
				`)
				require.Error(t, err)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.run(t, openTestStore(t))
		})
	}
}

func TestCatalogSchemaRejectsVariantArtifactMissingReferences(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	_, err := store.db.ExecContext(ctx, `
		INSERT INTO image_variant_artifacts (
			image_variant_id, artifact_type, blob_algorithm, blob_digest, source_sha256,
			simplestreams_item_name, simplestreams_ftype
		)
		VALUES (
			'img_missing', 'incus_metadata', 'sha256', 'digest-missing',
			'sha256-source', 'incus.tar.xz', 'incus.tar.xz'
		)
	`)
	require.Error(t, err)

	insertImageVariant(t, store, imageVariantFixture{
		ID:          "img_no_blob",
		ProductKey:  "imgsvr:no-blob",
		Fingerprint: "fingerprint-no-blob",
	})
	_, err = store.db.ExecContext(ctx, `
		INSERT INTO image_variant_artifacts (
			image_variant_id, artifact_type, blob_algorithm, blob_digest, source_sha256,
			simplestreams_item_name, simplestreams_ftype
		)
		VALUES (
			'img_no_blob', 'incus_metadata', 'sha256', 'digest-missing',
			'sha256-source', 'incus.tar.xz', 'incus.tar.xz'
		)
	`)
	require.Error(t, err)
}

func TestCatalogSchemaSupportsProjectionQueryShape(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	insertImageVariant(t, store, imageVariantFixture{
		ID:          "img_published",
		ProductKey:  "imgsvr:published",
		Fingerprint: "fingerprint-published",
	})
	insertImageVariant(t, store, imageVariantFixture{
		ID:           "img_tombstoned",
		VersionID:    "rv_20260430_2",
		Version:      "2026.04.30-2",
		Serial:       "20260430_2",
		ProductKey:   "imgsvr:tombstoned",
		Fingerprint:  "fingerprint-tombstoned",
		TombstonedAt: "2026-04-30T12:00:00Z",
	})
	insertCASBlob(t, store, "metadata-digest", "cas/sha256/me/metadata-digest", 123)
	insertCASBlob(t, store, "disk-digest", "cas/sha256/di/disk-digest", 456)
	insertImageVariantArtifact(
		t,
		store,
		"img_published",
		"incus_metadata",
		"metadata-digest",
		"incus.tar.xz",
		"incus.tar.xz",
	)
	insertImageVariantArtifact(t, store, "img_published", "root_disk", "disk-digest", "disk.qcow2", "disk-kvm.img")
	insertAlias(t, store, "alias_version", "2026.04.30-1", "version", "rv_20260430_1")
	insertAlias(t, store, "alias_stable", "stable", "mutable", "rv_20260430_1")
	insertAlias(t, store, "alias_tombstoned", "2026.04.30-2", "version", "rv_20260430_2")

	rows, err := store.db.QueryContext(ctx, `
		SELECT
			image_variants.id,
			COUNT(DISTINCT image_variant_artifacts.artifact_type) AS artifact_count,
			COUNT(DISTINCT aliases.alias) AS alias_count
		FROM image_variants
		JOIN release_versions ON release_versions.id = image_variants.release_version_id
		JOIN image_variant_artifacts ON image_variant_artifacts.image_variant_id = image_variants.id
		JOIN cas_blobs
			ON cas_blobs.algorithm = image_variant_artifacts.blob_algorithm
			AND cas_blobs.digest = image_variant_artifacts.blob_digest
		LEFT JOIN aliases ON aliases.release_version_id = release_versions.id
		WHERE image_variants.tombstoned_at IS NULL
			AND release_versions.tombstoned_at IS NULL
		GROUP BY image_variants.id
	`)
	require.NoError(t, err)
	defer rows.Close()

	require.True(t, rows.Next())

	var variantID string
	var artifactCount int
	var aliasCount int
	require.NoError(t, rows.Scan(&variantID, &artifactCount, &aliasCount))
	assert.Equal(t, "img_published", variantID)
	assert.Equal(t, 2, artifactCount)
	assert.Equal(t, 2, aliasCount)
	assert.False(t, rows.Next())
	require.NoError(t, rows.Err())
}

func TestCatalogSchemaRejectsDuplicateActivePublicationJobs(t *testing.T) {
	store := openTestStore(t)

	insertPublicationJob(t, store, "job_active_one", "received")

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO publication_jobs (
			id, state, release_name, version, os, architecture, variant, staging_path,
			publish_metadata_json, created_at, updated_at
		)
		VALUES (
			'job_active_two', 'publishing', 'ubuntu-base', '2026.04.30-1',
			'ubuntu', 'x86_64', 'default', 'staging/jobs/job_active_two',
			'{}', '2026-04-30T10:01:00Z', '2026-04-30T10:01:00Z'
		)
	`)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "constraint")
}

func TestCatalogSchemaAllowsSameVersionDifferentArchitectureActivePublicationJobs(t *testing.T) {
	store := openTestStore(t)

	insertPublicationJob(t, store, "job_active_one", "received")

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO publication_jobs (
			id, state, release_name, version, os, architecture, variant, staging_path,
			publish_metadata_json, created_at, updated_at
		)
		VALUES (
			'job_active_arm64', 'publishing', 'ubuntu-base', '2026.04.30-1',
			'ubuntu', 'aarch64', 'default', 'staging/jobs/job_active_arm64',
			'{}', '2026-04-30T10:01:00Z', '2026-04-30T10:01:00Z'
		)
	`)

	require.NoError(t, err)
}

func TestCatalogSchemaRejectsAppendOnlyTableMutation(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(t *testing.T, store *Store)
		updateSQL string
		deleteSQL string
	}{
		{
			name: "cas blobs",
			setup: func(t *testing.T, store *Store) {
				insertCASBlob(t, store, "immutable-blob", "cas/sha256/im/immutable-blob", 123)
			},
			updateSQL: "UPDATE cas_blobs SET size_bytes = 124 WHERE digest = 'immutable-blob'",
			deleteSQL: "DELETE FROM cas_blobs WHERE digest = 'immutable-blob'",
		},
		{
			name: "image variant artifacts",
			setup: func(t *testing.T, store *Store) {
				insertImageVariant(t, store, imageVariantFixture{
					ID:          "img_immutable_artifact",
					ProductKey:  "imgsvr:immutable-artifact",
					Fingerprint: "fingerprint-immutable-artifact",
				})
				insertCASBlob(t, store, "immutable-artifact", "cas/sha256/im/immutable-artifact", 123)
				insertImageVariantArtifact(
					t,
					store,
					"img_immutable_artifact",
					"incus_metadata",
					"immutable-artifact",
					"incus.tar.xz",
					"incus.tar.xz",
				)
			},
			updateSQL: `
				UPDATE image_variant_artifacts
				SET simplestreams_item_name = 'changed.tar.xz'
				WHERE image_variant_id = 'img_immutable_artifact'
			`,
			deleteSQL: "DELETE FROM image_variant_artifacts WHERE image_variant_id = 'img_immutable_artifact'",
		},
		{
			name: "publication job artifacts",
			setup: func(t *testing.T, store *Store) {
				insertPublicationJob(t, store, "job_immutable_artifact", "received")
				insertPublicationJobArtifact(t, store, "job_immutable_artifact")
			},
			updateSQL: "UPDATE publication_job_artifacts SET size_bytes = 124 WHERE job_id = 'job_immutable_artifact'",
			deleteSQL: "DELETE FROM publication_job_artifacts WHERE job_id = 'job_immutable_artifact'",
		},
		{
			name: "alias movements",
			setup: func(t *testing.T, store *Store) {
				insertAliasGuardFixtures(t, store)
				insertPublicationJob(t, store, "job_alias_movement", "published")
				insertAliasMovementFixture(t, store, "move_immutable", "alias_stable", "", "rv_20260430_1")
			},
			updateSQL: "UPDATE alias_movements SET moved_at = '2026-04-30T11:00:00Z' WHERE id = 'move_immutable'",
			deleteSQL: "DELETE FROM alias_movements WHERE id = 'move_immutable'",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := openTestStore(t)
			test.setup(t, store)

			_, err := store.db.ExecContext(context.Background(), test.updateSQL)
			require.Error(t, err)

			_, err = store.db.ExecContext(context.Background(), test.deleteSQL)
			require.Error(t, err)
		})
	}
}

func TestCatalogSchemaRejectsTerminalPublicationJobArtifactInsert(t *testing.T) {
	tests := []string{"published", "failed"}

	for _, state := range tests {
		t.Run(state, func(t *testing.T) {
			store := openTestStore(t)
			insertPublicationJob(t, store, "job_terminal_artifact_"+state, state)

			_, err := store.db.ExecContext(context.Background(), `
				INSERT INTO publication_job_artifacts (
					job_id, artifact_type, source_filename, staging_path, source_sha256, size_bytes
				)
				VALUES (?, 'incus_metadata', 'incus.tar.xz', ?, 'sha256-source', 123)
			`, "job_terminal_artifact_"+state, "staging/jobs/job_terminal_artifact_"+state+"/incus.tar.xz")

			require.Error(t, err)
		})
	}
}

func TestCatalogSchemaGuardsReleaseVersionMutation(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	insertReleaseVersion(t, store, "rv_guarded", "2026.04.30-guarded")

	_, err := store.db.ExecContext(ctx, `
		UPDATE release_versions
		SET version = '2026.04.30-changed'
		WHERE id = 'rv_guarded'
	`)
	require.Error(t, err)

	_, err = store.db.ExecContext(ctx, "DELETE FROM release_versions WHERE id = 'rv_guarded'")
	require.Error(t, err)

	_, err = store.db.ExecContext(ctx, `
		UPDATE release_versions
		SET tombstoned_at = '2026-04-30T11:00:00Z', tombstone_reason = 'removed'
		WHERE id = 'rv_guarded'
	`)
	require.NoError(t, err)

	_, err = store.db.ExecContext(ctx, `
		UPDATE release_versions
		SET tombstone_reason = 'changed reason'
		WHERE id = 'rv_guarded'
	`)
	require.Error(t, err)
}

func TestCatalogSchemaGuardsImageVariantMutation(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	insertImageVariant(t, store, imageVariantFixture{
		ID:          "img_guarded",
		ProductKey:  "imgsvr:guarded",
		Fingerprint: "fingerprint-guarded",
	})

	_, err := store.db.ExecContext(ctx, `
		UPDATE image_variants
		SET description = 'changed'
		WHERE id = 'img_guarded'
	`)
	require.Error(t, err)

	_, err = store.db.ExecContext(ctx, "DELETE FROM image_variants WHERE id = 'img_guarded'")
	require.Error(t, err)

	_, err = store.db.ExecContext(ctx, `
		UPDATE image_variants
		SET tombstoned_at = '2026-04-30T11:00:00Z', tombstone_reason = 'removed'
		WHERE id = 'img_guarded'
	`)
	require.NoError(t, err)

	_, err = store.db.ExecContext(ctx, `
		UPDATE image_variants
		SET tombstone_reason = 'changed reason'
		WHERE id = 'img_guarded'
	`)
	require.Error(t, err)
}

func TestCatalogSchemaGuardsAliasMutation(t *testing.T) {
	t.Run("immutable fields", func(t *testing.T) {
		tests := []struct {
			name string
			sql  string
		}{
			{
				name: "alias",
				sql:  "UPDATE aliases SET alias = 'changed' WHERE alias = 'stable'",
			},
			{
				name: "type",
				sql:  "UPDATE aliases SET alias_type = 'version' WHERE alias = 'stable'",
			},
			{
				name: "created at",
				sql:  "UPDATE aliases SET created_at = '2026-04-30T11:00:00Z' WHERE alias = 'stable'",
			},
		}

		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				store := openTestStore(t)
				insertAliasGuardFixtures(t, store)

				_, err := store.db.ExecContext(context.Background(), test.sql)
				require.Error(t, err)
			})
		}
	})

	t.Run("version alias movement", func(t *testing.T) {
		store := openTestStore(t)
		insertAliasGuardFixtures(t, store)

		_, err := store.db.ExecContext(context.Background(), `
			UPDATE aliases
			SET release_version_id = 'rv_20260430_2', updated_at = '2026-04-30T11:00:00Z'
			WHERE alias = '2026.04.30-1'
		`)

		require.Error(t, err)
	})

	t.Run("mutable alias movement", func(t *testing.T) {
		store := openTestStore(t)
		insertAliasGuardFixtures(t, store)

		_, err := store.db.ExecContext(context.Background(), `
			UPDATE aliases
			SET release_version_id = 'rv_20260430_2', updated_at = '2026-04-30T11:00:00Z'
			WHERE alias = 'stable'
		`)
		require.NoError(t, err)

		var versionID string
		require.NoError(t, store.db.QueryRowContext(
			context.Background(),
			"SELECT release_version_id FROM aliases WHERE alias = 'stable'",
		).Scan(&versionID))
		assert.Equal(t, "rv_20260430_2", versionID)
	})

	t.Run("delete", func(t *testing.T) {
		store := openTestStore(t)
		insertAliasGuardFixtures(t, store)

		_, err := store.db.ExecContext(
			context.Background(),
			"DELETE FROM aliases WHERE alias = 'stable'",
		)

		require.Error(t, err)
	})
}

func openTestStore(t *testing.T) *Store {
	t.Helper()

	store, err := Open(context.Background(), Config{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return store
}

func assertSchemaObjectExists(t *testing.T, store *Store, objectType string, name string) {
	t.Helper()

	var got string
	err := store.db.QueryRowContext(context.Background(), `
		SELECT name
		FROM sqlite_schema
		WHERE type = ? AND name = ?
	`, objectType, name).Scan(&got)

	require.NoError(t, err)
	assert.Equal(t, name, got)
}

type imageVariantFixture struct {
	ID            string
	VersionID     string
	Version       string
	Serial        string
	ProductKey    string
	Fingerprint   string
	TombstonedAt  string
	TombstoneNote string
}

func insertImageVariant(t *testing.T, store *Store, fixture imageVariantFixture) {
	t.Helper()

	if fixture.VersionID == "" {
		fixture.VersionID = "rv_20260430_1"
	}
	if fixture.Version == "" {
		fixture.Version = "2026.04.30-1"
	}
	if fixture.Serial == "" {
		fixture.Serial = "20260430_1"
	}
	insertReleaseVersion(t, store, fixture.VersionID, fixture.Version)

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO image_variants (
			id, release_version_id, os, os_release, architecture, simplestreams_architecture, variant,
			description, image_type, simplestreams_serial, simplestreams_product_key, incus_fingerprint,
			published_at, tombstoned_at, tombstone_reason, created_at, updated_at
		)
		VALUES (
			?, ?, 'ubuntu', 'noble', 'x86_64', 'amd64', 'default',
			'Ubuntu Noble base VM image', 'virtual-machine', ?, ?, ?,
			'2026-04-30T10:00:00Z', ?, ?, '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`, fixture.ID, fixture.VersionID, fixture.Serial, fixture.ProductKey, fixture.Fingerprint,
		nullableString(fixture.TombstonedAt), nullableString(fixture.TombstoneNote))
	require.NoError(t, err)
}

func insertReleaseVersion(t *testing.T, store *Store, id string, version string) {
	t.Helper()

	insertRelease(t, store)
	_, err := store.db.ExecContext(context.Background(), `
		INSERT OR IGNORE INTO release_versions (
			id, release_id, version, published_at, created_at, updated_at
		)
		VALUES (?, 'rel_ubuntu_base', ?, '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z')
	`, id, version)
	require.NoError(t, err)
}

func insertRelease(t *testing.T, store *Store) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT OR IGNORE INTO releases (id, name, title, description, created_at, updated_at)
		VALUES (
			'rel_ubuntu_base', 'ubuntu-base', 'Ubuntu Base', 'Ubuntu base VM release line',
			'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`)
	require.NoError(t, err)
}

func insertPublicationJob(t *testing.T, store *Store, id string, state string) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO publication_jobs (
			id, state, release_name, version, os, architecture, variant, staging_path,
			publish_metadata_json, created_at, updated_at
		)
		VALUES (
			?, ?, 'ubuntu-base', '2026.04.30-1', 'ubuntu', 'x86_64', 'default', ?,
			'{}', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`, id, state, "staging/jobs/"+id)
	require.NoError(t, err)
}

func insertPublicationJobArtifact(t *testing.T, store *Store, jobID string) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO publication_job_artifacts (
			job_id, artifact_type, source_filename, staging_path, source_sha256, size_bytes
		)
		VALUES (?, 'incus_metadata', 'incus.tar.xz', ?, 'sha256-source', 123)
	`, jobID, "staging/jobs/"+jobID+"/incus.tar.xz")
	require.NoError(t, err)
}

func insertCASBlob(t *testing.T, store *Store, digest string, path string, size int64) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
		VALUES ('sha256', ?, ?, ?, '2026-04-30T10:00:00Z')
	`, digest, size, path)
	require.NoError(t, err)
}

func insertImageVariantArtifact(
	t *testing.T,
	store *Store,
	variantID string,
	artifactType string,
	digest string,
	itemName string,
	ftype string,
) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO image_variant_artifacts (
			image_variant_id, artifact_type, blob_algorithm, blob_digest, source_sha256,
			simplestreams_item_name, simplestreams_ftype
		)
		VALUES (?, ?, 'sha256', ?, ?, ?, ?)
	`, variantID, artifactType, digest, "source-"+digest, itemName, ftype)
	require.NoError(t, err)
}

func insertAliasGuardFixtures(t *testing.T, store *Store) {
	t.Helper()

	insertImageVariant(t, store, imageVariantFixture{
		ID:          "img_alias_current",
		ProductKey:  "imgsvr:alias-current",
		Fingerprint: "fingerprint-alias-current",
	})
	insertImageVariant(t, store, imageVariantFixture{
		ID:          "img_alias_next",
		VersionID:   "rv_20260430_2",
		Version:     "2026.04.30-2",
		Serial:      "20260430_2",
		ProductKey:  "imgsvr:alias-next",
		Fingerprint: "fingerprint-alias-next",
	})
	insertAlias(t, store, "alias_version", "2026.04.30-1", "version", "rv_20260430_1")
	insertAlias(t, store, "alias_stable", "stable", "mutable", "rv_20260430_1")
}

func insertAlias(t *testing.T, store *Store, id string, alias string, aliasType string, versionID string) {
	t.Helper()

	insertReleaseVersion(t, store, versionID, versionForReleaseVersionID(versionID))
	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO aliases (id, release_id, alias, alias_type, release_version_id, created_at, updated_at)
		VALUES (?, 'rel_ubuntu_base', ?, ?, ?, '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z')
	`, id, alias, aliasType, versionID)
	require.NoError(t, err)
}

func insertAliasMovementFixture(
	t *testing.T,
	store *Store,
	id string,
	aliasID string,
	fromVersionID string,
	toVersionID string,
) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO alias_movements (
			id, alias_id, from_release_version_id, to_release_version_id, moved_at
		)
		VALUES (?, ?, ?, ?, '2026-04-30T10:00:00Z')
	`, id, aliasID, nullableString(fromVersionID), toVersionID)
	require.NoError(t, err)
}

func versionForReleaseVersionID(versionID string) string {
	switch versionID {
	case "rv_20260430_2":
		return "2026.04.30-2"
	default:
		return "2026.04.30-1"
	}
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}

	return value
}
