//go:build integration

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/store/storetest"
)

func TestCatalogRepositoryIntegration(t *testing.T) {
	storetest.RunCatalogRepositorySuite(t, storetest.Harness{
		NewRepository: func(t *testing.T) catalog.Repository {
			return openTestStore(t)
		},
		AliasTarget: func(t *testing.T, repo catalog.Repository, alias string) catalog.ReleaseVersionID {
			t.Helper()

			store := repo.(*Store)
			var releaseVersionID string
			err := store.db.QueryRowContext(context.Background(), `
				SELECT release_version_id
				FROM aliases
				WHERE alias = ?
			`, alias).Scan(&releaseVersionID)
			require.NoError(t, err)

			return catalog.ReleaseVersionID(releaseVersionID)
		},
		AliasMovementCount: func(t *testing.T, repo catalog.Repository) int {
			t.Helper()

			store := repo.(*Store)
			var count int
			err := store.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM alias_movements`).Scan(&count)
			require.NoError(t, err)

			return count
		},
		TombstoneVariant: func(t *testing.T, repo catalog.Repository, variantID catalog.ImageVariantID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.db.ExecContext(context.Background(), `
				UPDATE image_variants
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testSQLiteIntegrationTime()), "test tombstone", variantID)
			require.NoError(t, err)
		},
		TombstoneReleaseVersion: func(t *testing.T, repo catalog.Repository, versionID catalog.ReleaseVersionID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.db.ExecContext(context.Background(), `
				UPDATE release_versions
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testSQLiteIntegrationTime()), "test tombstone", versionID)
			require.NoError(t, err)
		},
		TombstoneFormat: func(t *testing.T, repo catalog.Repository, formatID catalog.ImageVariantFormatID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.db.ExecContext(context.Background(), `
				UPDATE image_variant_formats
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testSQLiteIntegrationTime()), "test tombstone", formatID)
			require.NoError(t, err)
		},
		TombstoneIncusMaterialization: func(
			t *testing.T,
			repo catalog.Repository,
			materializationID catalog.IncusMaterializationID,
		) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.db.ExecContext(context.Background(), `
				UPDATE incus_image_materializations
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testSQLiteIntegrationTime()), "test tombstone", materializationID)
			require.NoError(t, err)
		},
	})
}

func TestIntakeRepositoryIntegration(t *testing.T) {
	storetest.RunIntakeRepositorySuite(t, storetest.IntakeHarness{
		NewRepository: func(t *testing.T) storetest.IntakeRepository {
			return openTestStore(t)
		},
	})
}

func testSQLiteIntegrationTime() time.Time {
	return time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
}
