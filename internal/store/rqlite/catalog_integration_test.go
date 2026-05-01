//go:build integration

package rqlite

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/store/storetest"
)

func TestCatalogRepositoryIntegration(t *testing.T) {
	storetest.RunCatalogRepositorySuite(t, storetest.Harness{
		NewRepository: func(t *testing.T) catalog.Repository {
			return openTestRqliteStore(t)
		},
		AliasTarget: func(t *testing.T, repo catalog.Repository, alias string) catalog.ImageID {
			t.Helper()

			store := repo.(*Store)
			rows, err := store.client.query(context.Background(), `
				SELECT image_version_id
				FROM aliases
				WHERE alias = ?
			`, alias)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			imageID, err := imageIDValue(rows[0], "image_version_id")
			require.NoError(t, err)

			return imageID
		},
		AliasMovementCount: func(t *testing.T, repo catalog.Repository) int {
			t.Helper()

			store := repo.(*Store)
			rows, err := store.client.query(context.Background(), `SELECT COUNT(*) AS count FROM alias_movements`)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			count, err := intValue(rows[0], "count")
			require.NoError(t, err)

			return count
		},
		TombstoneImage: func(t *testing.T, repo catalog.Repository, imageID catalog.ImageID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
				UPDATE image_versions
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testRqliteIntegrationTime()), "test tombstone", imageID)})
			require.NoError(t, err)
		},
	})
}

func TestOpenRejectsMigrationChecksumDrift(t *testing.T) {
	ctx := context.Background()
	rqliteURL := startTestRqlite(t)
	store := openTestRqliteStoreAtURL(t, rqliteURL)

	_, err := store.client.execute(ctx, false, []statement{sqlStatement(`
		UPDATE `+migrationTableName+`
		SET checksum = ?
		WHERE version = ?
	`, "not-the-original-checksum", 2)})
	require.NoError(t, err)

	_, err = Open(ctx, Config{URL: rqliteURL})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "checksum drift")
}

func TestOpenAllowsConcurrentMigrationBootstrap(t *testing.T) {
	ctx := context.Background()
	rqliteURL := startTestRqlite(t)
	waitForTestRqliteLeader(t, rqliteURL)
	const openers = 8
	start := make(chan struct{})
	stores := make(chan *Store, openers)
	errs := make(chan error, openers)

	for range openers {
		go func() {
			<-start
			store, err := Open(ctx, Config{URL: rqliteURL})
			if err != nil {
				errs <- err
				return
			}
			stores <- store
			errs <- nil
		}()
	}

	close(start)
	for range openers {
		require.NoError(t, <-errs)
	}
	close(stores)
	for store := range stores {
		require.NoError(t, store.Close())
	}
}

func TestCompletePublicationBatchDoesNotPublishTerminalJob(t *testing.T) {
	ctx := context.Background()
	store := openTestRqliteStore(t)
	identity := catalog.Identity{
		Name:         "ubuntu-base",
		Version:      "2026.04.30-terminal",
		Architecture: "x86_64",
		Variant:      "default",
	}
	input := testRqliteCompletePublicationInput("job_terminal_race", "img_terminal_race", identity)
	insertRqlitePublicationJob(t, store, input.JobID, identity, catalog.JobFailed)

	_, err := store.client.execute(ctx, true, []statement{
		insertPublishedImageVersionStatement(input),
		markJobPublishedStatement(input.JobID, input.Image.ID, input.Image.Identity, input.CompletedAt),
	})

	require.Error(t, err)
	require.ErrorIs(t, mapRqliteConflict(err, "complete publication"), catalog.ErrConflict)
	_, err = store.GetImageVersion(ctx, input.Image.ID)
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrNotFound)
	job, err := store.GetPublicationJob(ctx, input.JobID)
	require.NoError(t, err)
	assert.Equal(t, catalog.JobFailed, job.State)
}

func TestAliasMovementDerivesSourceInsideBatch(t *testing.T) {
	ctx := context.Background()
	store := openTestRqliteStore(t)
	insertRqliteImageVersion(t, store, "img_alias_old", "2026.04.30-old")
	insertRqliteImageVersion(t, store, "img_alias_mid", "2026.04.30-mid")
	insertRqliteImageVersion(t, store, "img_alias_target", "2026.04.30-target")
	insertRqlitePublicationJob(t, store, "job_alias_move", catalog.Identity{
		Name:         "ubuntu-base",
		Version:      "2026.04.30-alias-job",
		Architecture: "x86_64",
		Variant:      "default",
	}, catalog.JobPublishing)
	insertRqliteAlias(t, store, "ubuntu-base/stable", catalog.AliasMutable, "img_alias_old")

	statements, err := store.aliasAssignmentStatement(
		ctx,
		"img_alias_target",
		"job_alias_move",
		catalog.AliasAssignment{
			Name:       "ubuntu-base/stable",
			Type:       catalog.AliasMutable,
			MovementID: "move_alias_stale_source",
		},
		formatTimestamp(testRqliteIntegrationTime().Add(time.Minute)),
	)
	require.NoError(t, err)
	_, err = store.client.execute(ctx, false, []statement{sqlStatement(`
		UPDATE aliases
		SET image_version_id = ?, updated_at = ?
		WHERE alias = ?
	`, "img_alias_mid", formatTimestamp(testRqliteIntegrationTime().Add(30*time.Second)), "ubuntu-base/stable")})
	require.NoError(t, err)

	_, err = store.client.execute(ctx, true, statements)

	require.NoError(t, err)
	assert.Equal(t, catalog.ImageID("img_alias_target"), rqliteAliasTarget(t, store, "ubuntu-base/stable"))
	fromImageID := rqliteAliasMovementSource(t, store, "move_alias_stale_source")
	require.NotNil(t, fromImageID)
	assert.Equal(t, catalog.ImageID("img_alias_mid"), *fromImageID)
}

func openTestRqliteStore(t *testing.T) *Store {
	t.Helper()

	rqliteURL := startTestRqlite(t)

	return openTestRqliteStoreAtURL(t, rqliteURL)
}

func openTestRqliteStoreAtURL(t *testing.T, rqliteURL string) *Store {
	t.Helper()

	ctx := context.Background()
	var store *Store
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		var openErr error
		store, openErr = Open(ctx, Config{URL: rqliteURL})
		assert.NoError(collect, openErr)
	}, 10*time.Second, 250*time.Millisecond)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return store
}

func startTestRqlite(t *testing.T) string {
	t.Helper()

	ctx := context.Background()
	container, err := testcontainers.Run(
		ctx,
		"rqlite/rqlite:10.0.1",
		testcontainers.WithEnv(map[string]string{
			"ENABLE_FK": "1",
		}),
		testcontainers.WithExposedPorts("4001/tcp"),
		testcontainers.WithWaitStrategy(
			wait.ForHTTP("/status").
				WithPort("4001/tcp").
				WithStartupTimeout(60*time.Second),
		),
	)
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)

	host, err := container.Host(ctx)
	require.NoError(t, err)
	port, err := container.MappedPort(ctx, "4001/tcp")
	require.NoError(t, err)

	return fmt.Sprintf("http://%s:%s", host, port.Port())
}

func waitForTestRqliteLeader(t *testing.T, rqliteURL string) {
	t.Helper()

	client, err := newClient(Config{URL: rqliteURL})
	require.NoError(t, err)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		rows, queryErr := client.query(context.Background(), `PRAGMA foreign_keys`)
		assert.NoError(collect, queryErr)
		assert.NotEmpty(collect, rows)
	}, 10*time.Second, 250*time.Millisecond)
}

func testRqliteIntegrationTime() time.Time {
	return time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
}

func testRqliteCompletePublicationInput(
	jobID catalog.JobID,
	imageID catalog.ImageID,
	identity catalog.Identity,
) catalog.CompletePublicationInput {
	return catalog.CompletePublicationInput{
		JobID: jobID,
		Image: catalog.ImageVersion{
			ID:                        imageID,
			Identity:                  identity,
			SimplestreamsArchitecture: "amd64",
			OS:                        "Ubuntu",
			Release:                   "noble",
			ReleaseTitle:              "Noble",
			Description:               "Ubuntu Noble base VM image",
			ImageType:                 catalog.ImageTypeVirtualMachine,
			SimplestreamsSerial:       "20260430_1",
			SimplestreamsProductKey:   "imgsrv:ubuntu-base:" + identity.Version + ":amd64:default",
			IncusFingerprint:          "fingerprint-" + string(imageID),
		},
		CompletedAt: testRqliteIntegrationTime(),
	}
}

func insertRqliteImageVersion(t *testing.T, store *Store, imageID catalog.ImageID, version string) {
	t.Helper()

	input := testRqliteCompletePublicationInput("", imageID, catalog.Identity{
		Name:         "ubuntu-base",
		Version:      version,
		Architecture: "x86_64",
		Variant:      "default",
	})
	_, err := store.client.execute(context.Background(), false, []statement{
		insertPublishedImageVersionStatement(input),
	})
	require.NoError(t, err)
}

func insertRqlitePublicationJob(
	t *testing.T,
	store *Store,
	jobID catalog.JobID,
	identity catalog.Identity,
	state catalog.JobState,
) {
	t.Helper()

	_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
		INSERT INTO publication_jobs (
			id, state, progress_percent, name, version, architecture, variant, staging_path,
			publish_metadata_json, created_at, updated_at
		)
		VALUES (?, ?, 0, ?, ?, ?, ?, ?, '{}', ?, ?)
	`,
		jobID,
		state,
		identity.Name,
		identity.Version,
		identity.Architecture,
		identity.Variant,
		"staging/jobs/"+string(jobID),
		formatTimestamp(testRqliteIntegrationTime()),
		formatTimestamp(testRqliteIntegrationTime()),
	)})
	require.NoError(t, err)
}

func insertRqliteAlias(
	t *testing.T,
	store *Store,
	alias string,
	aliasType catalog.AliasType,
	imageID catalog.ImageID,
) {
	t.Helper()

	_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
		INSERT INTO aliases (alias, alias_type, image_version_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
	`,
		alias,
		aliasType,
		imageID,
		formatTimestamp(testRqliteIntegrationTime()),
		formatTimestamp(testRqliteIntegrationTime()),
	)})
	require.NoError(t, err)
}

func rqliteAliasTarget(t *testing.T, store *Store, alias string) catalog.ImageID {
	t.Helper()

	rows, err := store.client.query(context.Background(), `
		SELECT image_version_id
		FROM aliases
		WHERE alias = ?
	`, alias)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	imageID, err := imageIDValue(rows[0], "image_version_id")
	require.NoError(t, err)

	return imageID
}

func rqliteAliasMovementSource(t *testing.T, store *Store, movementID string) *catalog.ImageID {
	t.Helper()

	rows, err := store.client.query(context.Background(), `
		SELECT from_image_version_id
		FROM alias_movements
		WHERE id = ?
	`, movementID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	value, err := optionalStringValue(rows[0], "from_image_version_id")
	require.NoError(t, err)
	if value == "" {
		return nil
	}
	imageID := catalog.ImageID(value)

	return &imageID
}
