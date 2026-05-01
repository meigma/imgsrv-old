//nolint:mnd // Shared integration fixtures use fixed sizes, counts, and progress values.
package storetest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

// Harness provides provider-specific setup and inspection hooks for catalog integration tests.
type Harness struct {
	// NewRepository returns a fresh catalog repository for one test.
	NewRepository func(*testing.T) catalog.Repository

	// AliasTarget returns the current image target for an alias.
	AliasTarget func(*testing.T, catalog.Repository, string) catalog.ImageID

	// AliasMovementCount returns the number of alias movement records.
	AliasMovementCount func(*testing.T, catalog.Repository) int

	// TombstoneImage tombstones an image version through provider-specific SQL.
	TombstoneImage func(*testing.T, catalog.Repository, catalog.ImageID)
}

// RunCatalogRepositorySuite runs the shared catalog repository integration suite.
//
//nolint:funlen // Keeping the shared provider contract in one suite makes provider parity obvious.
func RunCatalogRepositorySuite(t *testing.T, harness Harness) {
	t.Helper()

	t.Run("jobs reject duplicate active publications", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		identity := testIdentity("2026.04.30-1")

		job, err := repo.CreatePublicationJob(ctx, testCreateJobInput("job_active_one", identity))
		require.NoError(t, err)
		assert.Equal(t, catalog.JobReceived, job.State)
		assert.Equal(t, identity, job.Identity)
		assert.Equal(t, 0, job.ProgressPercent)

		_, err = repo.CreatePublicationJob(ctx, testCreateJobInput("job_active_two", identity))

		require.Error(t, err)
		assert.ErrorIs(t, err, catalog.ErrActivePublication)
	})

	t.Run("jobs record artifacts and terminal state", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		job := createCatalogJob(t, repo, "job_progress", testIdentity("2026.04.30-1"))
		startedAt := testTime().Add(time.Minute)

		artifact, err := repo.RecordJobArtifact(ctx, catalog.RecordJobArtifactInput{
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

		updated, err := repo.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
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
		failed, err := repo.FailPublicationJob(ctx, catalog.FailPublicationJobInput{
			ID:             job.ID,
			FailureMessage: "digest mismatch",
			FailedAt:       failedAt,
		})
		require.NoError(t, err)
		assert.Equal(t, catalog.JobFailed, failed.State)
		assert.Equal(t, "digest mismatch", failed.FailureMessage)
		require.NotNil(t, failed.FinishedAt)
		assert.True(t, failed.FinishedAt.Equal(failedAt))
	})

	t.Run("missing records return not found", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()

		_, err := repo.GetPublicationJob(ctx, catalog.JobID("missing_job"))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrNotFound)

		_, err = repo.GetImageVersion(ctx, catalog.ImageID("missing_image"))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrNotFound)

		_, err = repo.RecordJobArtifact(ctx, testRecordJobArtifactInput(t, "missing_job"))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrNotFound)
	})

	t.Run("lists only incomplete publication jobs", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		received := createCatalogJob(t, repo, "job_received", testIdentity("2026.04.30-1"))
		validating := createCatalogJob(t, repo, "job_validating", testIdentity("2026.04.30-2"))
		published := createCatalogJob(t, repo, "job_published", testIdentity("2026.04.30-3"))
		failed := createCatalogJob(t, repo, "job_failed", testIdentity("2026.04.30-4"))

		_, err := repo.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
			ID:              validating.ID,
			State:           catalog.JobValidating,
			ProgressPercent: 10,
			UpdatedAt:       testTime().Add(time.Minute),
		})
		require.NoError(t, err)
		_, err = repo.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
			ID:              published.ID,
			State:           catalog.JobPublishing,
			ProgressPercent: 90,
			UpdatedAt:       testTime().Add(2 * time.Minute),
		})
		require.NoError(t, err)
		_, err = repo.CompletePublication(
			ctx,
			testCompletePublicationInput(t, published.ID, "img_published", published.Identity, "published"),
		)
		require.NoError(t, err)
		_, err = repo.FailPublicationJob(ctx, catalog.FailPublicationJobInput{
			ID:             failed.ID,
			FailureMessage: "invalid metadata",
			FailedAt:       testTime().Add(3 * time.Minute),
		})
		require.NoError(t, err)

		jobs, err := repo.ListIncompletePublicationJobs(ctx)

		require.NoError(t, err)
		require.Len(t, jobs, 2)
		assert.Equal(t, received.ID, jobs[0].ID)
		assert.Equal(t, validating.ID, jobs[1].ID)
	})

	t.Run("terminal jobs cannot be rewound or receive artifacts", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		published := createCatalogJob(t, repo, "job_published_terminal", testIdentity("2026.04.30-1"))
		_, err := repo.CompletePublication(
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

		_, err = repo.SetPublicationJobState(ctx, catalog.SetPublicationJobStateInput{
			ID:              published.ID,
			State:           catalog.JobPublishing,
			ProgressPercent: 50,
			UpdatedAt:       testTime().Add(time.Minute),
		})
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrConflict)

		_, err = repo.RecordJobArtifact(ctx, testRecordJobArtifactInput(t, published.ID))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrConflict)
	})

	t.Run("complete publication commits visible catalog state", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		identity := testIdentity("2026.04.30-1")
		createCatalogJob(t, repo, "job_publish", identity)
		input := testCompletePublicationInput(t, "job_publish", "img_publish", identity, "publish")

		image, err := repo.CompletePublication(ctx, input)

		require.NoError(t, err)
		assert.Equal(t, catalog.ImageID("img_publish"), image.ID)
		assert.Equal(t, identity, image.Identity)
		require.Len(t, image.Artifacts, 2)
		require.Len(t, image.Aliases, 2)

		job, err := repo.GetPublicationJob(ctx, "job_publish")
		require.NoError(t, err)
		assert.Equal(t, catalog.JobPublished, job.State)
		assert.Equal(t, catalog.ImageID("img_publish"), job.ImageID)
		assert.Equal(t, 100, job.ProgressPercent)

		assert.Equal(t, 2, harness.AliasMovementCount(t, repo))
	})

	t.Run("complete publication is idempotent for existing content", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		identity := testIdentity("2026.04.30-1")
		createCatalogJob(t, repo, "job_publish", identity)
		input := testCompletePublicationInput(t, "job_publish", "img_publish", identity, "publish")
		_, err := repo.CompletePublication(ctx, input)
		require.NoError(t, err)

		createCatalogJob(t, repo, "job_publish_retry", identity)
		retry := input
		retry.JobID = "job_publish_retry"
		retry.CompletedAt = input.CompletedAt.Add(time.Minute)

		image, err := repo.CompletePublication(ctx, retry)

		require.NoError(t, err)
		assert.Equal(t, catalog.ImageID("img_publish"), image.ID)
		assert.Equal(t, 2, harness.AliasMovementCount(t, repo))
	})

	t.Run("complete publication rejects replay of a published job", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		firstIdentity := testIdentity("2026.04.30-1")
		createCatalogJob(t, repo, "job_first", firstIdentity)
		first := testCompletePublicationInput(t, "job_first", "img_first", firstIdentity, "first")
		_, err := repo.CompletePublication(ctx, first)
		require.NoError(t, err)

		secondIdentity := testIdentity("2026.04.30-2")
		createCatalogJob(t, repo, "job_second", secondIdentity)
		second := testCompletePublicationInput(t, "job_second", "img_second", secondIdentity, "second")
		_, err = repo.CompletePublication(ctx, second)
		require.NoError(t, err)

		_, err = repo.CompletePublication(ctx, first)

		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrConflict)
		assert.Equal(t, catalog.ImageID("img_second"), harness.AliasTarget(t, repo, "ubuntu-base/stable"))
		assert.Equal(t, 4, harness.AliasMovementCount(t, repo))
	})

	t.Run("complete publication applies aliases for existing content", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		firstIdentity := testIdentity("2026.04.30-1")
		createCatalogJob(t, repo, "job_first", firstIdentity)
		first := testCompletePublicationInput(t, "job_first", "img_first", firstIdentity, "first")
		first.Aliases = []catalog.AliasAssignment{
			{Name: firstIdentity.VersionAlias(), Type: catalog.AliasVersion, MovementID: "move_first_version"},
		}
		_, err := repo.CompletePublication(ctx, first)
		require.NoError(t, err)

		secondIdentity := testIdentity("2026.04.30-2")
		createCatalogJob(t, repo, "job_second", secondIdentity)
		second := testCompletePublicationInput(t, "job_second", "img_second", secondIdentity, "second")
		_, err = repo.CompletePublication(ctx, second)
		require.NoError(t, err)
		assert.Equal(t, catalog.ImageID("img_second"), harness.AliasTarget(t, repo, "ubuntu-base/stable"))

		createCatalogJob(t, repo, "job_first_retry", firstIdentity)
		retry := testCompletePublicationInput(t, "job_first_retry", "img_first_retry", firstIdentity, "first")
		retry.Image.SimplestreamsProductKey = first.Image.SimplestreamsProductKey
		retry.Aliases = []catalog.AliasAssignment{
			{Name: firstIdentity.VersionAlias(), Type: catalog.AliasVersion, MovementID: "move_first_retry_version"},
			{Name: "ubuntu-base/stable", Type: catalog.AliasMutable, MovementID: "move_first_retry_stable"},
		}

		image, err := repo.CompletePublication(ctx, retry)

		require.NoError(t, err)
		assert.Equal(t, catalog.ImageID("img_first"), image.ID)
		assert.Equal(t, catalog.ImageID("img_first"), harness.AliasTarget(t, repo, "ubuntu-base/stable"))
		assert.Equal(t, 4, harness.AliasMovementCount(t, repo))
	})

	t.Run("complete publication detects conflicts", func(t *testing.T) {
		tests := []struct {
			name string
			run  func(t *testing.T, repo catalog.Repository)
		}{
			{
				name: "different content for existing identity",
				run: func(t *testing.T, repo catalog.Repository) {
					identity := testIdentity("2026.04.30-1")
					createCatalogJob(t, repo, "job_original", identity)
					_, err := repo.CompletePublication(
						context.Background(),
						testCompletePublicationInput(t, "job_original", "img_original", identity, "original"),
					)
					require.NoError(t, err)
					createCatalogJob(t, repo, "job_conflict", identity)

					_, err = repo.CompletePublication(
						context.Background(),
						testCompletePublicationInput(t, "job_conflict", "img_conflict", identity, "different"),
					)
					require.Error(t, err)
					assert.ErrorIs(t, err, catalog.ErrConflict)
				},
			},
			{
				name: "different immutable image metadata for existing identity",
				run: func(t *testing.T, repo catalog.Repository) {
					identity := testIdentity("2026.04.30-1")
					original := testCompletePublicationInput(t, "job_original", "img_original", identity, "original")
					createCatalogJob(t, repo, "job_original", identity)
					_, err := repo.CompletePublication(context.Background(), original)
					require.NoError(t, err)
					createCatalogJob(t, repo, "job_conflict", identity)
					conflict := original
					conflict.JobID = "job_conflict"
					conflict.Image.Description = "changed description"

					_, err = repo.CompletePublication(context.Background(), conflict)

					require.Error(t, err)
					require.ErrorIs(t, err, catalog.ErrConflict)
				},
			},
			{
				name: "tombstoned identity reuse",
				run: func(t *testing.T, repo catalog.Repository) {
					identity := testIdentity("2026.04.30-1")
					createCatalogJob(t, repo, "job_original", identity)
					_, err := repo.CompletePublication(
						context.Background(),
						testCompletePublicationInput(t, "job_original", "img_original", identity, "original"),
					)
					require.NoError(t, err)
					harness.TombstoneImage(t, repo, "img_original")
					createCatalogJob(t, repo, "job_tombstone", identity)

					_, err = repo.CompletePublication(
						context.Background(),
						testCompletePublicationInput(t, "job_tombstone", "img_tombstone", identity, "original"),
					)
					require.Error(t, err)
					assert.ErrorIs(t, err, catalog.ErrConflict)
				},
			},
			{
				name: "version alias movement",
				run: func(t *testing.T, repo catalog.Repository) {
					firstIdentity := testIdentity("2026.04.30-1")
					createCatalogJob(t, repo, "job_first", firstIdentity)
					_, err := repo.CompletePublication(
						context.Background(),
						testCompletePublicationInput(t, "job_first", "img_first", firstIdentity, "first"),
					)
					require.NoError(t, err)

					secondIdentity := testIdentity("2026.04.30-2")
					createCatalogJob(t, repo, "job_second", secondIdentity)
					input := testCompletePublicationInput(t, "job_second", "img_second", secondIdentity, "second")
					input.Aliases = append(input.Aliases, catalog.AliasAssignment{
						Name:       firstIdentity.VersionAlias(),
						Type:       catalog.AliasVersion,
						MovementID: "move_version_conflict",
					})

					_, err = repo.CompletePublication(context.Background(), input)
					require.Error(t, err)
					require.ErrorIs(t, err, catalog.ErrConflict)
				},
			},
		}

		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				test.run(t, harness.NewRepository(t))
			})
		}
	})

	t.Run("projection excludes tombstoned images", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		publishedIdentity := testIdentity("2026.04.30-1")
		createCatalogJob(t, repo, "job_published", publishedIdentity)
		_, err := repo.CompletePublication(
			ctx,
			testCompletePublicationInput(t, "job_published", "img_published", publishedIdentity, "published"),
		)
		require.NoError(t, err)

		tombstonedIdentity := testIdentity("2026.04.30-2")
		tombstonedInput := testCompletePublicationInput(
			t,
			"job_tombstoned",
			"img_tombstoned",
			tombstonedIdentity,
			"tombstoned",
		)
		createCatalogJob(t, repo, tombstonedInput.JobID, tombstonedIdentity)
		_, err = repo.CompletePublication(ctx, tombstonedInput)
		require.NoError(t, err)
		harness.TombstoneImage(t, repo, "img_tombstoned")

		projections, err := repo.ListPublishedProjectionImages(ctx)

		require.NoError(t, err)
		require.Len(t, projections, 1)
		assert.Equal(t, catalog.ImageID("img_published"), projections[0].Image.ID)
	})
}

func createCatalogJob(
	t *testing.T,
	repo catalog.Repository,
	id catalog.JobID,
	identity catalog.Identity,
) catalog.PublicationJob {
	t.Helper()

	job, err := repo.CreatePublicationJob(context.Background(), testCreateJobInput(id, identity))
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
			Type:           catalog.ArtifactRootDisk,
			SourceFilename: "disk.qcow2",
			StagingPath:    "staging/jobs/" + string(jobID) + "/disk.qcow2",
			SourceSHA256:   mustCatalogDigest(t, "disk"),
			SizeBytes:      456,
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
	return time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
}

func testCompletePublicationInput(
	t *testing.T,
	jobID catalog.JobID,
	imageID catalog.ImageID,
	identity catalog.Identity,
	seed string,
) catalog.CompletePublicationInput {
	t.Helper()

	metadataDigest := mustCatalogDigest(t, seed+"metadata")
	diskDigest := mustCatalogDigest(t, seed+"disk")
	metadataPath, err := catalog.CASPathForDigest(metadataDigest)
	require.NoError(t, err)
	diskPath, err := catalog.CASPathForDigest(diskDigest)
	require.NoError(t, err)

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
			IncusFingerprint:          mustFingerprint(t, seed),
		},
		Artifacts: []catalog.ImageArtifact{
			{
				Type:                  catalog.ArtifactIncusMetadata,
				BlobDigest:            metadataDigest,
				SourceSHA256:          metadataDigest,
				SizeBytes:             123,
				CASPath:               metadataPath,
				SimplestreamsItemName: "incus.tar.xz",
				SimplestreamsFType:    "incus.tar.xz",
			},
			{
				Type:                  catalog.ArtifactRootDisk,
				BlobDigest:            diskDigest,
				SourceSHA256:          diskDigest,
				SizeBytes:             456,
				CASPath:               diskPath,
				SimplestreamsItemName: "disk.qcow2",
				SimplestreamsFType:    "disk-kvm.img",
			},
		},
		Aliases: []catalog.AliasAssignment{
			{Name: identity.VersionAlias(), Type: catalog.AliasVersion, MovementID: "move_" + seed + "_version"},
			{Name: "ubuntu-base/stable", Type: catalog.AliasMutable, MovementID: "move_" + seed + "_stable"},
		},
		CompletedAt: testTime(),
	}
}

func mustCatalogDigest(t *testing.T, content string) cas.Digest {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	digest, err := cas.ParseSHA256Digest(hex.EncodeToString(sum[:]))
	require.NoError(t, err)

	return digest
}

func mustFingerprint(t *testing.T, content string) string {
	t.Helper()

	sum := sha256.Sum256([]byte("fingerprint:" + content))

	return hex.EncodeToString(sum[:])
}
