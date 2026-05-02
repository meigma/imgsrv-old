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
		"image_variant_formats",
		"image_variants",
		"incus_image_materializations",
		"jobs",
		"publication_source_artifacts",
		"publication_jobs",
		"release_versions",
		"releases",
		"upload_sessions",
	}
	for _, table := range expectedTables {
		t.Run("table "+table, func(t *testing.T) {
			assertSchemaObjectExists(t, store, "table", table)
		})
	}

	expectedIndexes := []string{
		"aliases_release_alias_unique_idx",
		"cas_blobs_path_unique_idx",
		"image_variant_formats_type_unique_idx",
		"image_variants_identity_unique_idx",
		"incus_image_materializations_format_unique_idx",
		"incus_image_materializations_product_key_unique_idx",
		"jobs_active_key_unique_idx",
		"release_versions_identity_unique_idx",
		"releases_name_unique_idx",
		"upload_sessions_backend_ref_unique_idx",
		"upload_sessions_reconcile_idx",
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
		"image_variant_formats_guard_update",
		"image_variant_formats_no_delete",
		"image_variants_guard_update",
		"image_variants_no_delete",
		"incus_image_materializations_guard_update",
		"incus_image_materializations_no_delete",
		"incus_image_materializations_qcow2_insert",
		"publication_source_artifacts_match_job_format_insert",
		"publication_source_artifacts_no_delete",
		"publication_source_artifacts_no_terminal_insert",
		"publication_source_artifacts_no_update",
		"jobs_no_terminal_update",
		"publication_jobs_guard_update",
		"publication_jobs_no_delete",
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
		TombstonedAt:  "2026-04-30T10:30:00Z",
		TombstoneNote: "removed from test catalog",
	})

	_, err := store.db.ExecContext(ctx, `
		INSERT INTO image_variants (
			id, release_version_id, os, architecture, variant, published_at, created_at, updated_at
		)
		VALUES (
			'img_02', 'rv_20260430_1', 'ubuntu', 'x86_64', 'default',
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
					INSERT INTO jobs (
						id, kind, state, phase, progress_percent, active_key, created_at, updated_at
					)
					VALUES (
						'job_invalid_state', 'publication', 'waiting', 'received', 0,
						'ubuntu-base/2026.04.30-1/ubuntu/x86_64/default/qcow2',
						'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid job kind",
			run: func(t *testing.T, store *Store) {
				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO jobs (
						id, kind, state, phase, progress_percent, active_key, created_at, updated_at
					)
					VALUES (
						'job_invalid_kind', 'scan', 'queued', 'received', 0,
						'scan/example', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid job phase",
			run: func(t *testing.T, store *Store) {
				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO jobs (
						id, kind, state, phase, progress_percent, active_key, created_at, updated_at
					)
					VALUES (
						'job_invalid_phase', 'publication', 'queued', 'scanning', 0,
						'ubuntu-base/2026.04.30-1/ubuntu/x86_64/default/qcow2',
						'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid job format",
			run: func(t *testing.T, store *Store) {
				insertGenericJob(t, store, "job_invalid_format", "queued", "received", 0, "job-invalid-format")
				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO publication_jobs (
						job_id, release_name, version, os, architecture, variant, format, publish_metadata_json
					)
					VALUES (
						'job_invalid_format', 'ubuntu-base', '2026.04.30-1',
						'ubuntu', 'x86_64', 'default', 'iso', '{}'
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid image format",
			run: func(t *testing.T, store *Store) {
				insertImageVariant(t, store, imageVariantFixture{ID: "img_invalid_format"})
				insertCASBlob(t, store, "disk-invalid-format", "cas/sha256/di/disk-invalid-format", 456)
				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO image_variant_formats (
						id, image_variant_id, format, blob_algorithm, blob_digest, source_sha256,
						source_filename, published_at, created_at, updated_at
					)
					VALUES (
						'fmt_invalid_format', 'img_invalid_format', 'iso', 'sha256', 'disk-invalid-format',
						'source-disk-invalid-format', 'disk.iso',
						'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
					)
				`)
				require.Error(t, err)
			},
		},
		{
			name: "invalid alias type",
			run: func(t *testing.T, store *Store) {
				insertImageVariant(t, store, imageVariantFixture{ID: "img_invalid_alias_type"})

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
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.run(t, openTestStore(t))
		})
	}
}

func TestCatalogSchemaRejectsImageFormatMissingReferences(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	_, err := store.db.ExecContext(ctx, `
		INSERT INTO image_variant_formats (
			id, image_variant_id, format, blob_algorithm, blob_digest, source_sha256,
			source_filename, published_at, created_at, updated_at
		)
		VALUES (
			'fmt_missing_variant', 'img_missing', 'qcow2', 'sha256', 'disk-missing',
			'source-disk-missing', 'disk.qcow2',
			'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`)
	require.Error(t, err)

	insertImageVariant(t, store, imageVariantFixture{ID: "img_no_blob"})
	_, err = store.db.ExecContext(ctx, `
		INSERT INTO image_variant_formats (
			id, image_variant_id, format, blob_algorithm, blob_digest, source_sha256,
			source_filename, published_at, created_at, updated_at
		)
		VALUES (
			'fmt_missing_blob', 'img_no_blob', 'qcow2', 'sha256', 'disk-missing',
			'source-disk-missing', 'disk.qcow2',
			'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`)
	require.Error(t, err)
}

func TestCatalogSchemaRejectsIncusMaterializationForNonQCOW2Format(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	insertImageVariant(t, store, imageVariantFixture{ID: "img_iso_guard"})
	insertCASBlob(t, store, "iso-guard", "cas/sha256/is/iso-guard", 456)
	insertCASBlob(t, store, "metadata-guard", "cas/sha256/me/metadata-guard", 123)

	_, err := store.db.ExecContext(ctx, "PRAGMA ignore_check_constraints = ON")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := store.db.ExecContext(context.Background(), "PRAGMA ignore_check_constraints = OFF")
		require.NoError(t, cleanupErr)
	})
	_, err = store.db.ExecContext(ctx, `
		INSERT INTO image_variant_formats (
			id, image_variant_id, format, blob_algorithm, blob_digest, source_sha256,
			source_filename, published_at, created_at, updated_at
		)
		VALUES (
			'fmt_iso_guard', 'img_iso_guard', 'iso', 'sha256', 'iso-guard',
			'source-iso-guard', 'disk.iso',
			'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`)
	require.NoError(t, err)

	_, err = store.db.ExecContext(ctx, `
		INSERT INTO incus_image_materializations (
			id, image_format_id, metadata_blob_algorithm, metadata_blob_digest,
			metadata_source_sha256, simplestreams_architecture, simplestreams_serial,
			simplestreams_product_key, incus_fingerprint, published_at, created_at, updated_at
		)
		VALUES (
			'incus_iso_guard', 'fmt_iso_guard', 'sha256', 'metadata-guard',
			'source-metadata-guard', 'amd64', '20260430_1',
			'imgsrv:iso-guard', 'fingerprint-iso-guard',
			'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "qcow2")
}

func TestCatalogSchemaSupportsProjectionQueryShape(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	insertImageVariant(t, store, imageVariantFixture{ID: "img_published"})
	insertImageVariant(t, store, imageVariantFixture{
		ID:           "img_tombstoned",
		VersionID:    "rv_20260430_2",
		Version:      "2026.04.30-2",
		TombstonedAt: "2026-04-30T12:00:00Z",
	})
	insertTestImageVariantFormat(t, store, "fmt_published", "img_published", "disk-digest")
	insertTestIncusMaterialization(t, store, "incus_published", "fmt_published", "metadata-digest", "imgsrv:published")
	insertAlias(t, store, "alias_version", "2026.04.30-1", "version", "rv_20260430_1")
	insertAlias(t, store, "alias_stable", "stable", "mutable", "rv_20260430_1")
	insertAlias(t, store, "alias_tombstoned", "2026.04.30-2", "version", "rv_20260430_2")

	rows, err := store.db.QueryContext(ctx, `
		SELECT
			image_variants.id,
			image_variant_formats.format,
			incus_image_materializations.simplestreams_product_key,
			COUNT(DISTINCT aliases.alias) AS alias_count
		FROM incus_image_materializations
		JOIN image_variant_formats
			ON image_variant_formats.id = incus_image_materializations.image_format_id
		JOIN image_variants
			ON image_variants.id = image_variant_formats.image_variant_id
		JOIN release_versions
			ON release_versions.id = image_variants.release_version_id
		JOIN aliases
			ON aliases.release_version_id = release_versions.id
		WHERE image_variant_formats.format = 'qcow2'
			AND image_variants.tombstoned_at IS NULL
			AND image_variant_formats.tombstoned_at IS NULL
			AND incus_image_materializations.tombstoned_at IS NULL
			AND release_versions.tombstoned_at IS NULL
		GROUP BY image_variants.id, image_variant_formats.format, incus_image_materializations.simplestreams_product_key
	`)
	require.NoError(t, err)
	defer rows.Close()

	require.True(t, rows.Next())

	var variantID string
	var format string
	var productKey string
	var aliasCount int
	require.NoError(t, rows.Scan(&variantID, &format, &productKey, &aliasCount))
	assert.Equal(t, "img_published", variantID)
	assert.Equal(t, "qcow2", format)
	assert.Equal(t, "imgsrv:published", productKey)
	assert.Equal(t, 2, aliasCount)
	assert.False(t, rows.Next())
	require.NoError(t, rows.Err())
}

func TestCatalogSchemaRejectsDuplicateActivePublicationJobs(t *testing.T) {
	store := openTestStore(t)

	insertPublicationJob(t, store, "job_active_one", "queued")

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO jobs (
			id, kind, state, phase, progress_percent, active_key, created_at, updated_at
		)
		VALUES (
			'job_active_two', 'publication', 'running', 'publishing', 50,
			'ubuntu-base/2026.04.30-1/ubuntu/x86_64/default/qcow2',
			'2026-04-30T10:01:00Z', '2026-04-30T10:01:00Z'
		)
	`)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "constraint")
}

func TestCatalogSchemaAllowsSameVersionDifferentArchitectureActivePublicationJobs(t *testing.T) {
	store := openTestStore(t)

	insertPublicationJob(t, store, "job_active_one", "queued")
	insertPublicationJobWithArchitecture(t, store, "job_active_arm64", "running", "aarch64")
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
			name: "image variant formats",
			setup: func(t *testing.T, store *Store) {
				insertImageVariant(t, store, imageVariantFixture{ID: "img_immutable_format"})
				insertTestImageVariantFormat(t, store, "fmt_immutable", "img_immutable_format", "immutable-format")
			},
			updateSQL: `
				UPDATE image_variant_formats
				SET source_filename = 'changed.qcow2'
				WHERE id = 'fmt_immutable'
			`,
			deleteSQL: "DELETE FROM image_variant_formats WHERE id = 'fmt_immutable'",
		},
		{
			name: "incus materializations",
			setup: func(t *testing.T, store *Store) {
				insertImageVariant(t, store, imageVariantFixture{ID: "img_immutable_incus"})
				insertTestImageVariantFormat(
					t,
					store,
					"fmt_immutable_incus",
					"img_immutable_incus",
					"immutable-incus-disk",
				)
				insertTestIncusMaterialization(
					t,
					store,
					"incus_immutable",
					"fmt_immutable_incus",
					"immutable-incus-metadata",
					"imgsrv:immutable-incus",
				)
			},
			updateSQL: `
				UPDATE incus_image_materializations
				SET incus_fingerprint = 'changed'
				WHERE id = 'incus_immutable'
			`,
			deleteSQL: "DELETE FROM incus_image_materializations WHERE id = 'incus_immutable'",
		},
		{
			name: "publication job details",
			setup: func(t *testing.T, store *Store) {
				insertPublicationJob(t, store, "job_immutable_detail", "queued")
			},
			updateSQL: "UPDATE publication_jobs SET release_name = 'changed' WHERE job_id = 'job_immutable_detail'",
			deleteSQL: "DELETE FROM publication_jobs WHERE job_id = 'job_immutable_detail'",
		},
		{
			name: "publication source artifacts",
			setup: func(t *testing.T, store *Store) {
				insertPublicationJob(t, store, "job_immutable_upload", "queued")
				insertPublicationSourceArtifact(t, store, "job_immutable_upload")
			},
			updateSQL: "UPDATE publication_source_artifacts SET size_bytes = 124 WHERE job_id = 'job_immutable_upload'",
			deleteSQL: "DELETE FROM publication_source_artifacts WHERE job_id = 'job_immutable_upload'",
		},
		{
			name: "alias movements",
			setup: func(t *testing.T, store *Store) {
				insertAliasGuardFixtures(t, store)
				insertPublicationJob(t, store, "job_alias_movement", "succeeded")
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

func TestCatalogSchemaRejectsTerminalJobUpdate(t *testing.T) {
	store := openTestStore(t)
	insertPublicationJob(t, store, "job_terminal_update", "succeeded")

	_, err := store.db.ExecContext(context.Background(), `
		UPDATE jobs
		SET state = 'running', phase = 'publishing', progress_percent = 50
		WHERE id = 'job_terminal_update'
	`)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "terminal jobs")
}

func TestCatalogSchemaRejectsTerminalPublicationSourceArtifactInsert(t *testing.T) {
	tests := []string{"succeeded", "failed"}

	for _, state := range tests {
		t.Run(state, func(t *testing.T) {
			store := openTestStore(t)
			insertPublicationJob(t, store, "job_terminal_upload_"+state, state)

			_, err := store.db.ExecContext(context.Background(), `
				INSERT INTO publication_source_artifacts (
					job_id, format, source_filename, source_location_kind, source_location_value,
					source_sha256, size_bytes
				)
				VALUES (?, 'qcow2', 'disk.qcow2', 'local_path', ?, 'sha256-source', 123)
			`, "job_terminal_upload_"+state, "working/jobs/job_terminal_upload_"+state+"/disk.qcow2")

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
	insertImageVariant(t, store, imageVariantFixture{ID: "img_guarded"})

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

func TestCatalogSchemaAliasMovementsReferenceGenericJobs(t *testing.T) {
	store := openTestStore(t)
	insertAliasGuardFixtures(t, store)
	insertPublicationJob(t, store, "job_alias_fk", "succeeded")

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO alias_movements (
			id, alias_id, from_release_version_id, to_release_version_id, job_id, moved_at
		)
		VALUES (
			'move_with_job', 'alias_stable', 'rv_20260430_1', 'rv_20260430_2',
			'job_alias_fk', '2026-04-30T10:00:00Z'
		)
	`)
	require.NoError(t, err)

	_, err = store.db.ExecContext(context.Background(), `
		INSERT INTO alias_movements (
			id, alias_id, from_release_version_id, to_release_version_id, job_id, moved_at
		)
		VALUES (
			'move_missing_job', 'alias_stable', 'rv_20260430_1', 'rv_20260430_2',
			'missing_job', '2026-04-30T10:00:00Z'
		)
	`)
	require.Error(t, err)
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
	insertReleaseVersion(t, store, fixture.VersionID, fixture.Version)

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO image_variants (
			id, release_version_id, os, os_release, architecture, variant, description,
			published_at, tombstoned_at, tombstone_reason, created_at, updated_at
		)
		VALUES (
			?, ?, 'ubuntu', 'noble', 'x86_64', 'default', 'Ubuntu Noble base VM image',
			'2026-04-30T10:00:00Z', ?, ?, '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`, fixture.ID, fixture.VersionID, nullableString(fixture.TombstonedAt), nullableString(fixture.TombstoneNote))
	require.NoError(t, err)
}

func insertTestImageVariantFormat(t *testing.T, store *Store, id string, variantID string, digest string) {
	t.Helper()

	insertCASBlob(t, store, digest, "cas/sha256/"+digest[:2]+"/"+digest, 456)
	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO image_variant_formats (
			id, image_variant_id, format, blob_algorithm, blob_digest, source_sha256,
			source_filename, published_at, created_at, updated_at
		)
		VALUES (
			?, ?, 'qcow2', 'sha256', ?, ?, 'disk.qcow2',
			'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`, id, variantID, digest, "source-"+digest)
	require.NoError(t, err)
}

func insertTestIncusMaterialization(
	t *testing.T,
	store *Store,
	id string,
	formatID string,
	metadataDigest string,
	productKey string,
) {
	t.Helper()

	insertCASBlob(t, store, metadataDigest, "cas/sha256/"+metadataDigest[:2]+"/"+metadataDigest, 123)
	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO incus_image_materializations (
			id, image_format_id, metadata_blob_algorithm, metadata_blob_digest,
			metadata_source_sha256, simplestreams_architecture, simplestreams_serial,
			simplestreams_product_key, incus_fingerprint, published_at, created_at, updated_at
		)
		VALUES (
			?, ?, 'sha256', ?, ?, 'amd64', '20260430_1', ?, ?,
			'2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z', '2026-04-30T10:00:00Z'
		)
	`, id, formatID, metadataDigest, "source-"+metadataDigest, productKey, "fingerprint-"+id)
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

func insertGenericJob(
	t *testing.T,
	store *Store,
	id string,
	state string,
	phase string,
	progress int,
	activeKey string,
) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO jobs (
			id, kind, state, phase, progress_percent, active_key,
			failure_message, created_at, updated_at, started_at, finished_at
		)
		VALUES (
			?, 'publication', ?, ?, ?, ?, ?, '2026-04-30T10:00:00Z',
			'2026-04-30T10:00:00Z', ?, ?
		)
	`,
		id,
		state,
		phase,
		progress,
		activeKey,
		nullableString(failureMessageForJobState(state)),
		nullableString(startedAtForJobState(state)),
		nullableString(finishedAtForJobState(state)),
	)
	require.NoError(t, err)
}

func insertPublicationJob(t *testing.T, store *Store, id string, state string) {
	t.Helper()

	insertPublicationJobWithArchitecture(t, store, id, state, "x86_64")
}

func insertPublicationJobWithArchitecture(t *testing.T, store *Store, id string, state string, architecture string) {
	t.Helper()

	phase, progress := phaseAndProgressForJobState(state)
	activeKey := "ubuntu-base/2026.04.30-1/ubuntu/" + architecture + "/default/qcow2"
	insertGenericJob(t, store, id, state, phase, progress, activeKey)

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO publication_jobs (
			job_id, release_name, version, os, architecture, variant, format, publish_metadata_json
		)
		VALUES (?, 'ubuntu-base', '2026.04.30-1', 'ubuntu', ?, 'default', 'qcow2', '{}')
	`, id, architecture)
	require.NoError(t, err)
}

func insertPublicationSourceArtifact(t *testing.T, store *Store, jobID string) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT INTO publication_source_artifacts (
			job_id, format, source_filename, source_location_kind, source_location_value,
			source_sha256, size_bytes
		)
		VALUES (?, 'qcow2', 'disk.qcow2', 'local_path', ?, 'sha256-source', 123)
	`, jobID, "working/jobs/"+jobID+"/disk.qcow2")
	require.NoError(t, err)
}

func insertCASBlob(t *testing.T, store *Store, digest string, path string, size int64) {
	t.Helper()

	_, err := store.db.ExecContext(context.Background(), `
		INSERT OR IGNORE INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
		VALUES ('sha256', ?, ?, ?, '2026-04-30T10:00:00Z')
	`, digest, size, path)
	require.NoError(t, err)
}

func insertAliasGuardFixtures(t *testing.T, store *Store) {
	t.Helper()

	insertImageVariant(t, store, imageVariantFixture{ID: "img_alias_current"})
	insertImageVariant(t, store, imageVariantFixture{
		ID:        "img_alias_next",
		VersionID: "rv_20260430_2",
		Version:   "2026.04.30-2",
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

func phaseAndProgressForJobState(state string) (string, int) {
	switch state {
	case "running":
		return "publishing", 50
	case "succeeded":
		return "published", 100
	case "failed":
		return "publishing", 50
	default:
		return "received", 0
	}
}

func failureMessageForJobState(state string) string {
	if state == "failed" {
		return "test failure"
	}

	return ""
}

func startedAtForJobState(state string) string {
	if state == "running" || state == "succeeded" || state == "failed" {
		return "2026-04-30T10:00:00Z"
	}

	return ""
}

func finishedAtForJobState(state string) string {
	if state == "succeeded" || state == "failed" {
		return "2026-04-30T10:01:00Z"
	}

	return ""
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}

	return value
}
