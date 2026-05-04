//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
	"github.com/meigma/imgsrv/internal/storage"
	"github.com/meigma/imgsrv/internal/store/storetest"
)

func TestCatalogRepositoryIntegration(t *testing.T) {
	server := newTestPostgresServer(t)

	storetest.RunCatalogRepositorySuite(t, storetest.Harness{
		NewRepository: func(t *testing.T) catalog.Repository {
			return server.openStore(t)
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
			`, formatTimestamp(testPostgresIntegrationTime()), "test tombstone", variantID)
			require.NoError(t, err)
		},
		TombstoneReleaseVersion: func(t *testing.T, repo catalog.Repository, versionID catalog.ReleaseVersionID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.db.ExecContext(context.Background(), `
				UPDATE release_versions
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testPostgresIntegrationTime()), "test tombstone", versionID)
			require.NoError(t, err)
		},
		TombstoneFormat: func(t *testing.T, repo catalog.Repository, formatID catalog.ImageVariantFormatID) {
			t.Helper()

			store := repo.(*Store)
			_, err := store.db.ExecContext(context.Background(), `
				UPDATE image_variant_formats
				SET tombstoned_at = ?, tombstone_reason = ?
				WHERE id = ?
			`, formatTimestamp(testPostgresIntegrationTime()), "test tombstone", formatID)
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
			`, formatTimestamp(testPostgresIntegrationTime()), "test tombstone", materializationID)
			require.NoError(t, err)
		},
	})
}

func TestIntakeRepositoryIntegration(t *testing.T) {
	server := newTestPostgresServer(t)

	storetest.RunIntakeRepositorySuite(t, storetest.IntakeHarness{
		NewRepository: func(t *testing.T) storetest.IntakeRepository {
			return server.openStore(t)
		},
	})
}

func TestOpenRequiresURL(t *testing.T) {
	_, err := Open(context.Background(), Config{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "postgres url is required")
}

func TestOpenAppliesCatalogSchema(t *testing.T) {
	server := newTestPostgresServer(t)
	store := server.openStore(t)

	version, err := store.SchemaVersion(context.Background())

	require.NoError(t, err)
	assert.Equal(t, int64(3), version)
}

func TestOpenSerializesConcurrentPostgresMigrations(t *testing.T) {
	server := newTestPostgresServer(t)
	ctx := context.Background()
	databaseURL := server.createDatabaseURL(t)

	lockDB, err := sql.Open(databaseDriverName, databaseURL)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, lockDB.Close())
	})
	lockConn, err := lockDB.Conn(ctx)
	require.NoError(t, err)
	defer func() { _ = lockConn.Close() }()
	_, err = lockConn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, int64(postgresMigrationLockID))
	require.NoError(t, err)

	done := make(chan testPostgresOpenResult, 2)
	for range 2 {
		go func() {
			store, err := Open(ctx, Config{URL: databaseURL})
			done <- testPostgresOpenResult{store: store, err: err}
		}()
	}
	assertPostgresOpenBlocked(t, done)

	_, err = lockConn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, int64(postgresMigrationLockID))
	require.NoError(t, err)

	first := receivePostgresOpenResult(t, done)
	second := receivePostgresOpenResult(t, done)
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	t.Cleanup(func() {
		require.NoError(t, first.store.Close())
		require.NoError(t, second.store.Close())
	})

	version, err := first.store.SchemaVersion(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3), version)
}

func TestListReconcilableUploadSessionsComparesPostgresTimestampsChronologically(t *testing.T) {
	server := newTestPostgresServer(t)
	store := server.openStore(t)
	ctx := context.Background()

	now := time.Date(2026, 4, 30, 12, 0, 0, 100_000_000, time.UTC)
	expiredAtWholeSecond := time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
	unexpiredAtFractionalSecond := time.Date(2026, 4, 30, 12, 0, 0, 200_000_000, time.UTC)
	expired, err := store.CreateUploadSession(ctx, testPostgresCreateUploadSessionInput(
		"upl_pg_expired_whole_second",
		"2026.04.30-expired-whole-second",
		expiredAtWholeSecond,
		now.Add(-time.Hour),
	))
	require.NoError(t, err)
	unexpired, err := store.CreateUploadSession(ctx, testPostgresCreateUploadSessionInput(
		"upl_pg_unexpired_fractional",
		"2026.04.30-unexpired-fractional",
		unexpiredAtFractionalSecond,
		now.Add(-time.Hour),
	))
	require.NoError(t, err)

	sessions, err := store.ListReconcilableUploadSessions(ctx, now)

	require.NoError(t, err)
	assert.Contains(t, testPostgresUploadSessionIDs(sessions), expired.ID)
	assert.NotContains(t, testPostgresUploadSessionIDs(sessions), unexpired.ID)
}

func TestRecordPublicationSourceArtifactWaitsForTerminalTransition(t *testing.T) {
	server := newTestPostgresServer(t)
	store := server.openStore(t)
	ctx := context.Background()

	job, err := store.CreatePublicationJob(ctx, testPostgresCreateJobInput(
		"job_source_lock",
		testPostgresIdentity("2026.04.30-lock", "x86_64"),
	))
	require.NoError(t, err)

	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	finishedAt := testPostgresIntegrationTime().Add(time.Minute)
	_, err = tx.ExecContext(ctx, `
		UPDATE jobs
		SET state = ?, failure_message = ?, updated_at = ?, finished_at = ?
		WHERE id = ?
	`,
		catalog.JobFailed,
		"terminal transition",
		formatTimestamp(finishedAt),
		formatTimestamp(finishedAt),
		job.ID,
	)
	require.NoError(t, err)

	source := testPostgresSourceArtifact(t, job.ID)
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		_, recordErr := store.RecordPublicationSourceArtifact(ctx, catalog.RecordPublicationSourceArtifactInput{
			JobID:  job.ID,
			Source: source,
		})
		done <- recordErr
	}()

	<-started
	assertPostgresOperationBlocked(t, done)
	require.NoError(t, tx.Commit())

	err = receivePostgresOperationError(t, done)
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrConflict)

	found, err := store.GetPublicationJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Empty(t, found.Sources)
}

func TestEnsureReleaseHandlesConcurrentCompatibleInsert(t *testing.T) {
	server := newTestPostgresServer(t)
	store := server.openStore(t)
	ctx := context.Background()
	release := testPostgresRelease()
	now := testPostgresIntegrationTime()

	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO releases (id, name, title, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		release.ID,
		release.Name,
		sqlNullableString(release.Title),
		sqlNullableString(release.Description),
		formatTimestamp(now),
		formatTimestamp(now),
	)
	require.NoError(t, err)

	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		done <- runTestPostgresTransaction(ctx, store, func(tx *transaction) error {
			return ensureRelease(ctx, tx, release, now)
		})
	}()

	<-started
	assertPostgresOperationBlocked(t, done)
	require.NoError(t, tx.Commit())
	require.NoError(t, receivePostgresOperationError(t, done))
}

func TestEnsureReleaseVersionHandlesConcurrentCompatibleInsert(t *testing.T) {
	server := newTestPostgresServer(t)
	store := server.openStore(t)
	ctx := context.Background()
	release := testPostgresRelease()
	version := testPostgresReleaseVersion(release.ID)
	now := testPostgresIntegrationTime()
	insertTestPostgresRelease(t, ctx, store, release, now)

	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO release_versions (
			id, release_id, version, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		version.ID,
		version.ReleaseID,
		version.Version,
		formatTimestamp(now),
		formatTimestamp(now),
		formatTimestamp(now),
	)
	require.NoError(t, err)

	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		done <- runTestPostgresTransaction(ctx, store, func(tx *transaction) error {
			return ensureReleaseVersion(ctx, tx, version, now)
		})
	}()

	<-started
	assertPostgresOperationBlocked(t, done)
	require.NoError(t, tx.Commit())
	require.NoError(t, receivePostgresOperationError(t, done))
}

func TestInsertCatalogCASBlobHandlesConcurrentCompatibleInsert(t *testing.T) {
	server := newTestPostgresServer(t)
	store := server.openStore(t)
	ctx := context.Background()
	now := testPostgresIntegrationTime()
	digest := mustPostgresDigest(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	casPath := mustPostgresCASPath(t, digest)

	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
		VALUES (?, ?, ?, ?, ?)
	`,
		storage.AlgorithmSHA256,
		digest.String(),
		int64(456),
		casPath,
		formatTimestamp(now),
	)
	require.NoError(t, err)

	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		done <- runTestPostgresTransaction(ctx, store, func(tx *transaction) error {
			return insertCatalogCASBlob(ctx, tx, digest, 456, casPath, now)
		})
	}()

	<-started
	assertPostgresOperationBlocked(t, done)
	require.NoError(t, tx.Commit())
	require.NoError(t, receivePostgresOperationError(t, done))
}

func TestApplyAliasAssignmentHandlesConcurrentCompatibleInsert(t *testing.T) {
	server := newTestPostgresServer(t)
	store := server.openStore(t)
	ctx := context.Background()
	release := testPostgresRelease()
	version := testPostgresReleaseVersion(release.ID)
	now := testPostgresIntegrationTime()
	job, err := store.CreatePublicationJob(ctx, testPostgresCreateJobInput(
		"job_alias_insert",
		testPostgresIdentity(version.Version, "x86_64"),
	))
	require.NoError(t, err)
	insertTestPostgresRelease(t, ctx, store, release, now)
	insertTestPostgresReleaseVersion(t, ctx, store, version, now)

	assignment := catalog.AliasAssignment{
		Name:       version.Version,
		Type:       catalog.AliasVersion,
		MovementID: "move_alias_insert_first",
	}
	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, applyAliasAssignments(
		ctx,
		tx,
		release,
		version.ID,
		job.ID,
		[]catalog.AliasAssignment{assignment},
		formatTimestamp(now),
	))

	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		done <- runTestPostgresTransaction(ctx, store, func(tx *transaction) error {
			assignment := assignment
			assignment.MovementID = "move_alias_insert_second"

			return applyAliasAssignments(ctx, tx, release, version.ID, job.ID, []catalog.AliasAssignment{assignment}, formatTimestamp(now))
		})
	}()

	<-started
	assertPostgresOperationBlocked(t, done)
	require.NoError(t, tx.Commit())
	require.NoError(t, receivePostgresOperationError(t, done))

	var movementCount int
	err = store.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM alias_movements
		WHERE alias_id = ?
	`, aliasID(release.ID, assignment.Name)).Scan(&movementCount)
	require.NoError(t, err)
	assert.Equal(t, 1, movementCount)
}

func TestApplyAliasAssignmentReadsMutableAliasAfterConcurrentMove(t *testing.T) {
	server := newTestPostgresServer(t)
	store := server.openStore(t)
	ctx := context.Background()
	release := testPostgresRelease()
	firstVersion := testPostgresReleaseVersionFor(release.ID, "2026.04.30-1")
	secondVersion := testPostgresReleaseVersionFor(release.ID, "2026.04.30-2")
	thirdVersion := testPostgresReleaseVersionFor(release.ID, "2026.04.30-3")
	now := testPostgresIntegrationTime()
	firstJob := createTestPostgresPublicationJob(t, ctx, store, "job_alias_first", firstVersion.Version, "x86_64")
	secondJob := createTestPostgresPublicationJob(t, ctx, store, "job_alias_second", secondVersion.Version, "x86_64")
	thirdJob := createTestPostgresPublicationJob(t, ctx, store, "job_alias_third", thirdVersion.Version, "x86_64")
	insertTestPostgresRelease(t, ctx, store, release, now)
	insertTestPostgresReleaseVersion(t, ctx, store, firstVersion, now)
	insertTestPostgresReleaseVersion(t, ctx, store, secondVersion, now)
	insertTestPostgresReleaseVersion(t, ctx, store, thirdVersion, now)

	initial := catalog.AliasAssignment{
		Name:       "stable",
		Type:       catalog.AliasMutable,
		MovementID: "move_alias_initial",
	}
	require.NoError(t, runTestPostgresTransaction(ctx, store, func(tx *transaction) error {
		return applyAliasAssignments(
			ctx,
			tx,
			release,
			firstVersion.ID,
			firstJob.ID,
			[]catalog.AliasAssignment{initial},
			formatTimestamp(now),
		)
	}))

	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, applyAliasAssignments(
		ctx,
		tx,
		release,
		secondVersion.ID,
		secondJob.ID,
		[]catalog.AliasAssignment{{
			Name:       "stable",
			Type:       catalog.AliasMutable,
			MovementID: "move_alias_second",
		}},
		formatTimestamp(now.Add(time.Minute)),
	))

	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		done <- runTestPostgresTransaction(ctx, store, func(tx *transaction) error {
			return applyAliasAssignments(
				ctx,
				tx,
				release,
				thirdVersion.ID,
				thirdJob.ID,
				[]catalog.AliasAssignment{{
					Name:       "stable",
					Type:       catalog.AliasMutable,
					MovementID: "move_alias_third",
				}},
				formatTimestamp(now.Add(2*time.Minute)),
			)
		})
	}()

	<-started
	assertPostgresOperationBlocked(t, done)
	require.NoError(t, tx.Commit())
	require.NoError(t, receivePostgresOperationError(t, done))

	var fromVersionID catalog.ReleaseVersionID
	var currentVersionID catalog.ReleaseVersionID
	err = store.db.QueryRowContext(ctx, `
		SELECT from_release_version_id
		FROM alias_movements
		WHERE id = ?
	`, "move_alias_third").Scan(&fromVersionID)
	require.NoError(t, err)
	err = store.db.QueryRowContext(ctx, `
		SELECT release_version_id
		FROM aliases
		WHERE id = ?
	`, aliasID(release.ID, "stable")).Scan(&currentVersionID)
	require.NoError(t, err)
	assert.Equal(t, secondVersion.ID, fromVersionID)
	assert.Equal(t, thirdVersion.ID, currentVersionID)
}

type testPostgresServer struct {
	url     string
	adminDB *sql.DB
	nextDB  atomic.Int64
}

func newTestPostgresServer(t *testing.T) *testPostgresServer {
	t.Helper()

	ctx := context.Background()
	container, err := tcpostgres.Run(
		ctx,
		"postgres:16-alpine",
		tcpostgres.WithDatabase("imgsrv"),
		tcpostgres.WithUsername("imgsrv"),
		tcpostgres.WithPassword("imgsrv"),
		tcpostgres.BasicWaitStrategies(),
	)
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)

	connectionURL, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	adminDB, err := sql.Open(databaseDriverName, connectionURL)
	require.NoError(t, err)
	require.NoError(t, adminDB.PingContext(ctx))
	t.Cleanup(func() {
		require.NoError(t, adminDB.Close())
	})

	return &testPostgresServer{
		url:     connectionURL,
		adminDB: adminDB,
	}
}

func (server *testPostgresServer) openStore(t *testing.T) *Store {
	t.Helper()

	store, err := Open(context.Background(), Config{URL: server.createDatabaseURL(t)})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})

	return store
}

func (server *testPostgresServer) createDatabaseURL(t *testing.T) string {
	t.Helper()

	ctx := context.Background()
	name := fmt.Sprintf("imgsrv_test_%d", server.nextDB.Add(1))
	_, err := server.adminDB.ExecContext(ctx, "CREATE DATABASE "+quoteIdentifier(name))
	require.NoError(t, err)

	return databaseURL(server.url, name)
}

func databaseURL(rawURL string, databaseName string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + databaseName

	return parsed.String()
}

func quoteIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

func testPostgresIntegrationTime() time.Time {
	return time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
}

func testPostgresCreateJobInput(
	id catalog.JobID,
	identity catalog.VariantIdentity,
) catalog.CreatePublicationJobInput {
	return catalog.CreatePublicationJobInput{
		ID:                  id,
		Identity:            identity,
		Format:              catalog.ImageFormatQCOW2,
		PublishMetadataJSON: `{"release":"ubuntu-base"}`,
		CreatedAt:           testPostgresIntegrationTime(),
	}
}

func testPostgresIdentity(version string, architecture string) catalog.VariantIdentity {
	return catalog.VariantIdentity{
		ReleaseName:  "ubuntu-base",
		Version:      version,
		OS:           "ubuntu",
		Architecture: architecture,
		Variant:      "default",
	}
}

func testPostgresSourceArtifact(t *testing.T, jobID catalog.JobID) catalog.AcceptedSourceArtifact {
	t.Helper()

	return catalog.AcceptedSourceArtifact{
		Format:         catalog.ImageFormatQCOW2,
		SourceFilename: "disk.qcow2",
		Location: catalog.SourceLocation{
			Kind:  catalog.SourceLocationPendingImage,
			Value: "ingress/jobs/" + string(jobID) + "/source.qcow2",
		},
		SourceSHA256: mustPostgresDigest(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
		SizeBytes:    456,
	}
}

func testPostgresRelease() catalog.Release {
	return catalog.Release{
		ID:          "rel_ubuntu_base",
		Name:        "ubuntu-base",
		Title:       "Ubuntu Base",
		Description: "Ubuntu base VM release line",
	}
}

func testPostgresReleaseVersion(releaseID catalog.ReleaseID) catalog.ReleaseVersion {
	return testPostgresReleaseVersionFor(releaseID, "2026.04.30")
}

func testPostgresReleaseVersionFor(releaseID catalog.ReleaseID, version string) catalog.ReleaseVersion {
	return catalog.ReleaseVersion{
		ID:        catalog.ReleaseVersionID("rv_" + strings.NewReplacer(".", "_", "-", "_").Replace(version)),
		ReleaseID: releaseID,
		Version:   version,
	}
}

func testPostgresCreateUploadSessionInput(
	id intake.UploadSessionID,
	version string,
	expiresAt time.Time,
	createdAt time.Time,
) intake.CreateUploadSessionInput {
	return intake.CreateUploadSessionInput{
		ID: id,
		BackendRef: intake.UploadBackendRef{
			Kind: intake.UploadBackendMultipart,
			ID:   string(id),
		},
		Intent: intake.PublicationIntent{
			Identity:            testPostgresIdentity(version, "x86_64"),
			Format:              catalog.ImageFormatQCOW2,
			PublishMetadataJSON: `{"release":"ubuntu-base"}`,
		},
		ExpiresAt: expiresAt,
		CreatedAt: createdAt,
	}
}

func createTestPostgresPublicationJob(
	t *testing.T,
	ctx context.Context,
	store *Store,
	id catalog.JobID,
	version string,
	architecture string,
) catalog.PublicationJob {
	t.Helper()

	job, err := store.CreatePublicationJob(ctx, testPostgresCreateJobInput(
		id,
		testPostgresIdentity(version, architecture),
	))
	require.NoError(t, err)

	return job
}

func insertTestPostgresRelease(
	t *testing.T,
	ctx context.Context,
	store *Store,
	release catalog.Release,
	createdAt time.Time,
) {
	t.Helper()

	_, err := store.db.ExecContext(ctx, `
		INSERT INTO releases (id, name, title, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		release.ID,
		release.Name,
		sqlNullableString(release.Title),
		sqlNullableString(release.Description),
		formatTimestamp(createdAt),
		formatTimestamp(createdAt),
	)
	require.NoError(t, err)
}

func insertTestPostgresReleaseVersion(
	t *testing.T,
	ctx context.Context,
	store *Store,
	version catalog.ReleaseVersion,
	publishedAt time.Time,
) {
	t.Helper()

	_, err := store.db.ExecContext(ctx, `
		INSERT INTO release_versions (
			id, release_id, version, published_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		version.ID,
		version.ReleaseID,
		version.Version,
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
		formatTimestamp(publishedAt),
	)
	require.NoError(t, err)
}

func mustPostgresDigest(t *testing.T, value string) storage.Digest {
	t.Helper()

	digest, err := storage.ParseSHA256Digest(value)
	require.NoError(t, err)

	return digest
}

func mustPostgresCASPath(t *testing.T, digest storage.Digest) string {
	t.Helper()

	path, err := catalog.CASPathForDigest(digest)
	require.NoError(t, err)

	return path
}

func runTestPostgresTransaction(
	ctx context.Context,
	store *Store,
	fn func(*transaction) error,
) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()

		return err
	}

	return tx.Commit()
}

func assertPostgresOperationBlocked(t *testing.T, done <-chan error) {
	t.Helper()

	select {
	case err := <-done:
		require.Failf(t, "operation completed before blocker was released", "err: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

func receivePostgresOperationError(t *testing.T, done <-chan error) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		require.FailNow(t, "operation did not complete after blocker was released")
		return nil
	}
}

type testPostgresOpenResult struct {
	store *Store
	err   error
}

func assertPostgresOpenBlocked(t *testing.T, done <-chan testPostgresOpenResult) {
	t.Helper()

	select {
	case result := <-done:
		if result.store != nil {
			require.NoError(t, result.store.Close())
		}
		require.Failf(t, "open completed before migration lock was released", "err: %v", result.err)
	case <-time.After(300 * time.Millisecond):
	}
}

func receivePostgresOpenResult(t *testing.T, done <-chan testPostgresOpenResult) testPostgresOpenResult {
	t.Helper()

	select {
	case result := <-done:
		return result
	case <-time.After(10 * time.Second):
		require.FailNow(t, "open did not complete after migration lock was released")
		return testPostgresOpenResult{}
	}
}

func testPostgresUploadSessionIDs(sessions []intake.UploadSession) []intake.UploadSessionID {
	ids := make([]intake.UploadSessionID, 0, len(sessions))
	for _, session := range sessions {
		ids = append(ids, session.ID)
	}

	return ids
}
