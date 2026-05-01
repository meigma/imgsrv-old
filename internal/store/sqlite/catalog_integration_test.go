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
		AliasTarget: func(t *testing.T, repo catalog.Repository, alias string) catalog.ImageID {
			t.Helper()

			store := repo.(*Store)
			var imageID string
			err := store.db.QueryRowContext(context.Background(), `
				SELECT image_version_id
				FROM aliases
				WHERE alias = ?
			`, alias).Scan(&imageID)
			require.NoError(t, err)

			return catalog.ImageID(imageID)
		},
		AliasMovementCount: func(t *testing.T, repo catalog.Repository) int {
			t.Helper()

			store := repo.(*Store)
			var count int
			err := store.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM alias_movements`).Scan(&count)
			require.NoError(t, err)

			return count
		},
		TombstoneImage: func(t *testing.T, repo catalog.Repository, imageID catalog.ImageID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.db.ExecContext(context.Background(), `
				UPDATE image_versions
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testSQLiteIntegrationTime()), "test tombstone", imageID)
			require.NoError(t, err)
		},
	})
}

func testSQLiteIntegrationTime() time.Time {
	return time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
}
