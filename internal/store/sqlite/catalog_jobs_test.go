package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
)

func TestCatalogCreatePublicationJobRejectsDuplicateActive(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	identity := testIdentity("2026.04.30-1")

	job, err := store.CreatePublicationJob(ctx, testCreateJobInput("job_active_one", identity))
	require.NoError(t, err)
	assert.Equal(t, catalog.JobReceived, job.State)
	assert.Equal(t, identity, job.Identity)
	assert.Equal(t, 0, job.ProgressPercent)

	_, err = store.CreatePublicationJob(ctx, testCreateJobInput("job_active_two", identity))

	require.Error(t, err)
	assert.ErrorIs(t, err, catalog.ErrActivePublication)
}

func TestCatalogRecordsArtifactsAndUpdatesJobState(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	job := createCatalogJob(t, store, "job_progress", testIdentity("2026.04.30-1"))
	startedAt := testTime().Add(time.Minute)

	artifact, err := store.RecordJobArtifact(ctx, catalog.RecordJobArtifactInput{
		JobID: job.ID,
		Artifact: catalog.JobArtifact{
			Type:           catalog.ArtifactIncusMetadata,
			SourceFilename: "incus.tar.xz",
			StagingPath:    "staging/jobs/job_progress/incus.tar.xz",
			SourceSHA256:   mustCatalogDigest(t, "metadata"),
			SizeBytes:      123,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, catalog.ArtifactIncusMetadata, artifact.Type)

	updated, err := store.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
		ID:              job.ID,
		State:           catalog.JobValidating,
		ProgressPercent: 25,
		UpdatedAt:       startedAt,
		StartedAt:       &startedAt,
	})
	require.NoError(t, err)
	assert.Equal(t, catalog.JobValidating, updated.State)
	assert.Equal(t, 25, updated.ProgressPercent)
	require.NotNil(t, updated.StartedAt)
	assert.True(t, updated.StartedAt.Equal(startedAt))
	require.Len(t, updated.Artifacts, 1)

	failedAt := testTime().Add(2 * time.Minute)
	failed, err := store.FailPublicationJob(ctx, catalog.FailPublicationJobInput{
		ID:             job.ID,
		FailureMessage: "digest mismatch",
		FailedAt:       failedAt,
	})
	require.NoError(t, err)
	assert.Equal(t, catalog.JobFailed, failed.State)
	assert.Equal(t, "digest mismatch", failed.FailureMessage)
	require.NotNil(t, failed.FinishedAt)
	assert.True(t, failed.FinishedAt.Equal(failedAt))
}

func TestCatalogMissingRecordsReturnNotFound(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	_, err := store.GetPublicationJob(ctx, catalog.JobID("missing_job"))
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrNotFound)

	_, err = store.GetImageVersion(ctx, catalog.ImageID("missing_image"))
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrNotFound)

	_, err = store.RecordJobArtifact(ctx, testRecordJobArtifactInput(t, "missing_job"))
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrNotFound)
}

func TestCatalogListsOnlyIncompletePublicationJobs(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	received := createCatalogJob(t, store, "job_received", testIdentity("2026.04.30-1"))
	validating := createCatalogJob(t, store, "job_validating", testIdentity("2026.04.30-2"))
	published := createCatalogJob(t, store, "job_published", testIdentity("2026.04.30-3"))
	failed := createCatalogJob(t, store, "job_failed", testIdentity("2026.04.30-4"))

	_, err := store.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
		ID:              validating.ID,
		State:           catalog.JobValidating,
		ProgressPercent: 10,
		UpdatedAt:       testTime().Add(time.Minute),
	})
	require.NoError(t, err)
	_, err = store.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
		ID:              published.ID,
		State:           catalog.JobPublishing,
		ProgressPercent: 90,
		UpdatedAt:       testTime().Add(2 * time.Minute),
	})
	require.NoError(t, err)
	_, err = store.CompletePublication(
		ctx,
		testCompletePublicationInput(t, published.ID, "img_published", published.Identity, "published"),
	)
	require.NoError(t, err)
	_, err = store.FailPublicationJob(ctx, catalog.FailPublicationJobInput{
		ID:             failed.ID,
		FailureMessage: "invalid metadata",
		FailedAt:       testTime().Add(3 * time.Minute),
	})
	require.NoError(t, err)

	jobs, err := store.ListIncompletePublicationJobs(ctx)

	require.NoError(t, err)
	require.Len(t, jobs, 2)
	assert.Equal(t, received.ID, jobs[0].ID)
	assert.Equal(t, validating.ID, jobs[1].ID)
}

func TestCatalogSetPublicationJobStateRejectsTerminalStateInputs(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	job := createCatalogJob(t, store, "job_terminal_input", testIdentity("2026.04.30-1"))

	_, err := store.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
		ID:              job.ID,
		State:           catalog.JobPublished,
		ProgressPercent: 100,
		UpdatedAt:       testTime().Add(time.Minute),
	})
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrInvalid)

	_, err = store.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
		ID:              job.ID,
		State:           catalog.JobFailed,
		ProgressPercent: 100,
		UpdatedAt:       testTime().Add(time.Minute),
	})
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrInvalid)
}

func TestCatalogTerminalPublicationJobsCannotBeRewound(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	published := createCatalogJob(t, store, "job_published_terminal", testIdentity("2026.04.30-1"))
	_, err := store.CompletePublication(
		ctx,
		testCompletePublicationInput(
			t,
			published.ID,
			"img_published_terminal",
			published.Identity,
			"published_terminal",
		),
	)
	require.NoError(t, err)

	_, err = store.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
		ID:              published.ID,
		State:           catalog.JobPublishing,
		ProgressPercent: 50,
		UpdatedAt:       testTime().Add(time.Minute),
	})
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrConflict)

	_, err = store.FailPublicationJob(ctx, catalog.FailPublicationJobInput{
		ID:             published.ID,
		FailureMessage: "too late",
		FailedAt:       testTime().Add(2 * time.Minute),
	})
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrConflict)

	failed := createCatalogJob(t, store, "job_failed_terminal", testIdentity("2026.04.30-2"))
	_, err = store.FailPublicationJob(ctx, catalog.FailPublicationJobInput{
		ID:             failed.ID,
		FailureMessage: "invalid metadata",
		FailedAt:       testTime().Add(3 * time.Minute),
	})
	require.NoError(t, err)

	_, err = store.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
		ID:              failed.ID,
		State:           catalog.JobValidating,
		ProgressPercent: 25,
		UpdatedAt:       testTime().Add(4 * time.Minute),
	})
	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrConflict)
}

func TestCatalogTerminalPublicationJobsRejectArtifacts(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	published := createCatalogJob(
		t,
		store,
		"job_published_artifact",
		testIdentity("2026.04.30-1"),
	)
	_, err := store.CompletePublication(
		ctx,
		testCompletePublicationInput(
			t,
			published.ID,
			"img_published_artifact",
			published.Identity,
			"published_artifact",
		),
	)
	require.NoError(t, err)

	_, err = store.RecordJobArtifact(ctx, testRecordJobArtifactInput(t, published.ID))

	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrConflict)

	failed := createCatalogJob(t, store, "job_failed_artifact", testIdentity("2026.04.30-2"))
	_, err = store.FailPublicationJob(ctx, catalog.FailPublicationJobInput{
		ID:             failed.ID,
		FailureMessage: "invalid metadata",
		FailedAt:       testTime().Add(time.Minute),
	})
	require.NoError(t, err)

	_, err = store.RecordJobArtifact(ctx, testRecordJobArtifactInput(t, failed.ID))

	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrConflict)
}

func createCatalogJob(
	t *testing.T,
	store *Store,
	id catalog.JobID,
	identity catalog.Identity,
) catalog.PublicationJob {
	t.Helper()

	job, err := store.CreatePublicationJob(context.Background(), testCreateJobInput(id, identity))
	require.NoError(t, err)

	return job
}

func testCreateJobInput(id catalog.JobID, identity catalog.Identity) catalog.CreatePublicationJobInput {
	return catalog.CreatePublicationJobInput{
		ID:                  id,
		Identity:            identity,
		StagingPath:         "staging/jobs/" + string(id),
		PublishMetadataJSON: `{"name":"ubuntu-base"}`,
		CreatedAt:           testTime(),
	}
}

func testRecordJobArtifactInput(t *testing.T, jobID catalog.JobID) catalog.RecordJobArtifactInput {
	t.Helper()

	return catalog.RecordJobArtifactInput{
		JobID: jobID,
		Artifact: catalog.JobArtifact{
			Type:           catalog.ArtifactIncusMetadata,
			SourceFilename: "incus.tar.xz",
			StagingPath:    "staging/jobs/" + string(jobID) + "/incus.tar.xz",
			SourceSHA256:   mustCatalogDigest(t, "metadata"),
			SizeBytes:      123,
		},
	}
}

func testIdentity(version string) catalog.Identity {
	return catalog.Identity{
		Name:         "ubuntu-base",
		Version:      version,
		Architecture: "x86_64",
		Variant:      "default",
	}
}

func testTime() time.Time {
	return time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
}
