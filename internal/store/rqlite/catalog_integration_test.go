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

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/store/storetest"
)

func TestCatalogRepositoryIntegration(t *testing.T) {
	storetest.RunCatalogRepositorySuite(t, storetest.Harness{
		NewRepository: func(t *testing.T) catalog.Repository {
			return openTestRqliteStore(t)
		},
		AliasTarget: func(t *testing.T, repo catalog.Repository, alias string) catalog.ReleaseVersionID {
			t.Helper()

			store := repo.(*Store)
			rows, err := store.client.query(context.Background(), `
				SELECT release_version_id
				FROM aliases
				WHERE alias = ?
			`, alias)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			releaseVersionID, err := releaseVersionIDValue(rows[0], "release_version_id")
			require.NoError(t, err)

			return releaseVersionID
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
		TombstoneVariant: func(t *testing.T, repo catalog.Repository, variantID catalog.ImageVariantID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
				UPDATE image_variants
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testRqliteIntegrationTime()), "test tombstone", variantID)})
			require.NoError(t, err)
		},
		TombstoneReleaseVersion: func(t *testing.T, repo catalog.Repository, versionID catalog.ReleaseVersionID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
				UPDATE release_versions
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testRqliteIntegrationTime()), "test tombstone", versionID)})
			require.NoError(t, err)
		},
		TombstoneFormat: func(t *testing.T, repo catalog.Repository, formatID catalog.ImageVariantFormatID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
				UPDATE image_variant_formats
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testRqliteIntegrationTime()), "test tombstone", formatID)})
			require.NoError(t, err)
		},
		TombstoneIncusMaterialization: func(
			t *testing.T,
			repo catalog.Repository,
			materializationID catalog.IncusMaterializationID,
		) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
				UPDATE incus_image_materializations
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testRqliteIntegrationTime()), "test tombstone", materializationID)})
			require.NoError(t, err)
		},
	})
}

func TestIntakeRepositoryIntegration(t *testing.T) {
	storetest.RunIntakeRepositorySuite(t, storetest.IntakeHarness{
		NewRepository: func(t *testing.T) storetest.IntakeRepository {
			return openTestRqliteStore(t)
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
	identity := catalog.VariantIdentity{
		ReleaseName:  "ubuntu-base",
		Version:      "2026.04.30-terminal",
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	}
	input := testRqliteCompletePublicationInput("job_terminal_race", "img_terminal_race", identity)
	insertRqlitePublicationJob(t, store, input.JobID, identity, catalog.JobFailed)

	identityStatements, err := store.releaseIdentityStatements(ctx, input)
	require.NoError(t, err)
	statements := append(identityStatements, insertPublishedImageVariantStatement(input))
	statements = append(
		statements,
		updatePublicationJobResultStatement(input.JobID, input.Variant.ID, input.Format.ID),
		markPublicationJobSucceededStatement(
			input.JobID,
			input.Variant.ID,
			input.Format.ID,
			input.Variant.Identity,
			input.Format.Format,
			input.CompletedAt,
		),
	)
	_, err = store.client.execute(ctx, true, statements)

	require.Error(t, err)
	require.ErrorIs(t, mapRqliteConflict(err, "complete publication"), catalog.ErrConflict)
	_, err = store.GetImageVariant(ctx, input.Variant.ID)
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrNotFound)
	job, err := store.GetPublicationJob(ctx, input.JobID)
	require.NoError(t, err)
	assert.Equal(t, catalog.JobFailed, job.State)
}

func TestAliasMovementDerivesSourceInsideBatch(t *testing.T) {
	ctx := context.Background()
	store := openTestRqliteStore(t)
	oldInput := insertRqliteImageVariant(t, store, "img_alias_old", "2026.04.30-old")
	midInput := insertRqliteImageVariant(t, store, "img_alias_mid", "2026.04.30-mid")
	targetInput := insertRqliteImageVariant(t, store, "img_alias_target", "2026.04.30-target")
	insertRqlitePublicationJob(t, store, "job_alias_move", catalog.VariantIdentity{
		ReleaseName:  "ubuntu-base",
		Version:      "2026.04.30-alias-job",
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	}, catalog.JobRunning)
	insertRqliteAlias(t, store, "stable", catalog.AliasMutable, oldInput.Release, oldInput.ReleaseVersion.ID)

	statements, err := store.aliasAssignmentStatement(
		ctx,
		targetInput.Release,
		targetInput.ReleaseVersion.ID,
		"job_alias_move",
		catalog.AliasAssignment{
			Name:       "stable",
			Type:       catalog.AliasMutable,
			MovementID: "move_alias_stale_source",
		},
		formatTimestamp(testRqliteIntegrationTime().Add(time.Minute)),
	)
	require.NoError(t, err)
	_, err = store.client.execute(ctx, false, []statement{sqlStatement(`
		UPDATE aliases
		SET release_version_id = ?, updated_at = ?
		WHERE alias = ?
	`, midInput.ReleaseVersion.ID, formatTimestamp(testRqliteIntegrationTime().Add(30*time.Second)), "stable")})
	require.NoError(t, err)

	_, err = store.client.execute(ctx, true, statements)

	require.NoError(t, err)
	assert.Equal(t, targetInput.ReleaseVersion.ID, rqliteAliasTarget(t, store, "stable"))
	fromVersionID := rqliteAliasMovementSource(t, store, "move_alias_stale_source")
	require.NotNil(t, fromVersionID)
	assert.Equal(t, midInput.ReleaseVersion.ID, *fromVersionID)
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
	variantID catalog.ImageVariantID,
	identity catalog.VariantIdentity,
) catalog.CompletePublicationInput {
	metadataDigest := mustRqliteDigest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	diskDigest := mustRqliteDigest("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	metadataPath, err := catalog.CASPathForDigest(metadataDigest)
	if err != nil {
		panic(err)
	}
	diskPath, err := catalog.CASPathForDigest(diskDigest)
	if err != nil {
		panic(err)
	}
	formatID := catalog.ImageVariantFormatID("fmt_" + string(variantID))
	release := catalog.Release{
		ID:          "rel_ubuntu_base",
		Name:        "ubuntu-base",
		Title:       "Ubuntu Base",
		Description: "Ubuntu base VM release line",
	}
	releaseVersion := catalog.ReleaseVersion{
		ID:        catalog.ReleaseVersionID("rv_" + string(variantID)),
		ReleaseID: release.ID,
		Version:   identity.Version,
	}

	return catalog.CompletePublicationInput{
		JobID:          jobID,
		Release:        release,
		ReleaseVersion: releaseVersion,
		Variant: catalog.ImageVariant{
			ID:               variantID,
			ReleaseVersionID: releaseVersion.ID,
			Identity:         identity,
			OSRelease:        "noble",
			Description:      "Ubuntu Noble base VM image",
		},
		Format: catalog.ImageVariantFormat{
			ID:             formatID,
			ImageVariantID: variantID,
			Format:         catalog.ImageFormatQCOW2,
			BlobDigest:     diskDigest,
			SourceSHA256:   diskDigest,
			SourceFilename: "disk.qcow2",
			SizeBytes:      456,
			CASPath:        diskPath,
		},
		IncusMaterialization: &catalog.IncusMaterialization{
			ID:                        catalog.IncusMaterializationID("incus_" + string(variantID)),
			ImageFormatID:             formatID,
			MetadataBlobDigest:        metadataDigest,
			MetadataSourceSHA256:      metadataDigest,
			MetadataSizeBytes:         123,
			MetadataCASPath:           metadataPath,
			SimplestreamsArchitecture: "amd64",
			SimplestreamsSerial:       "20260430_1",
			SimplestreamsProductKey:   "imgsrv:ubuntu-base:" + identity.Version + ":amd64:default",
			IncusFingerprint:          "fingerprint-" + string(variantID),
		},
		CompletedAt: testRqliteIntegrationTime(),
	}
}

func insertRqliteImageVariant(
	t *testing.T,
	store *Store,
	variantID catalog.ImageVariantID,
	version string,
) catalog.CompletePublicationInput {
	t.Helper()

	input := testRqliteCompletePublicationInput("", variantID, catalog.VariantIdentity{
		ReleaseName:  "ubuntu-base",
		Version:      version,
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	})
	statements, err := store.releaseIdentityStatements(context.Background(), input)
	require.NoError(t, err)
	statements = append(statements, insertPublishedImageVariantStatement(input))
	_, err = store.client.execute(context.Background(), true, statements)
	require.NoError(t, err)

	return input
}

func insertRqlitePublicationJob(
	t *testing.T,
	store *Store,
	jobID catalog.JobID,
	identity catalog.VariantIdentity,
	state catalog.JobState,
) {
	t.Helper()

	_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
		INSERT INTO jobs (
			id, kind, state, phase, progress_percent, active_key,
			failure_message, created_at, updated_at, started_at, finished_at
		)
		VALUES (?, 'publication', ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		jobID,
		state,
		jobPhaseForState(state),
		jobProgressForState(state),
		catalog.PublicationActiveKey(identity, catalog.ImageFormatQCOW2),
		optionalString(failureMessageForState(state)),
		formatTimestamp(testRqliteIntegrationTime()),
		formatTimestamp(testRqliteIntegrationTime()),
		optionalString(startedAtForState(state)),
		optionalString(finishedAtForState(state)),
	), sqlStatement(`
		INSERT INTO publication_jobs (
			job_id, release_name, version, os, architecture, variant, format, publish_metadata_json
		)
		VALUES (?, ?, ?, ?, ?, ?, 'qcow2', '{}')
	`,
		jobID,
		identity.ReleaseName,
		identity.Version,
		identity.OS,
		identity.Architecture,
		identity.Variant,
	)})
	require.NoError(t, err)
}

func jobPhaseForState(state catalog.JobState) catalog.JobPhase {
	switch state {
	case catalog.JobRunning:
		return catalog.JobPhasePublishing
	case catalog.JobSucceeded:
		return catalog.JobPhasePublished
	case catalog.JobFailed:
		return catalog.JobPhasePublishing
	default:
		return catalog.JobPhaseReceived
	}
}

func jobProgressForState(state catalog.JobState) int {
	switch state {
	case catalog.JobRunning:
		return 50
	case catalog.JobSucceeded:
		return 100
	case catalog.JobFailed:
		return 50
	default:
		return 0
	}
}

func failureMessageForState(state catalog.JobState) string {
	if state == catalog.JobFailed {
		return "test failure"
	}

	return ""
}

func startedAtForState(state catalog.JobState) string {
	if state == catalog.JobRunning || state == catalog.JobSucceeded || state == catalog.JobFailed {
		return formatTimestamp(testRqliteIntegrationTime())
	}

	return ""
}

func finishedAtForState(state catalog.JobState) string {
	if state == catalog.JobSucceeded || state == catalog.JobFailed {
		return formatTimestamp(testRqliteIntegrationTime().Add(time.Minute))
	}

	return ""
}

func optionalString(value string) any {
	if value == "" {
		return nil
	}

	return value
}

func mustRqliteDigest(value string) cas.Digest {
	digest, err := cas.ParseSHA256Digest(value)
	if err != nil {
		panic(err)
	}

	return digest
}

func insertRqliteAlias(
	t *testing.T,
	store *Store,
	alias string,
	aliasType catalog.AliasType,
	release catalog.Release,
	releaseVersionID catalog.ReleaseVersionID,
) {
	t.Helper()

	_, err := store.client.execute(context.Background(), false, []statement{sqlStatement(`
		INSERT INTO aliases (id, release_id, alias, alias_type, release_version_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`,
		aliasID(release.ID, alias),
		release.ID,
		alias,
		aliasType,
		releaseVersionID,
		formatTimestamp(testRqliteIntegrationTime()),
		formatTimestamp(testRqliteIntegrationTime()),
	)})
	require.NoError(t, err)
}

func rqliteAliasTarget(t *testing.T, store *Store, alias string) catalog.ReleaseVersionID {
	t.Helper()

	rows, err := store.client.query(context.Background(), `
		SELECT release_version_id
		FROM aliases
		WHERE alias = ?
	`, alias)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	versionID, err := releaseVersionIDValue(rows[0], "release_version_id")
	require.NoError(t, err)

	return versionID
}

func rqliteAliasMovementSource(t *testing.T, store *Store, movementID string) *catalog.ReleaseVersionID {
	t.Helper()

	rows, err := store.client.query(context.Background(), `
		SELECT from_release_version_id
		FROM alias_movements
		WHERE id = ?
	`, movementID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	value, err := optionalStringValue(rows[0], "from_release_version_id")
	require.NoError(t, err)
	if value == "" {
		return nil
	}
	versionID := catalog.ReleaseVersionID(value)

	return &versionID
}
