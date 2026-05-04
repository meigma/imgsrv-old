//nolint:mnd // Shared integration fixtures use fixed sizes, counts, and progress values.
package storetest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/storage"
)

// Harness provides provider-specific setup and inspection hooks for catalog integration tests.
type Harness struct {
	// NewRepository returns a fresh catalog repository for one test.
	NewRepository func(*testing.T) catalog.Repository

	// AliasTarget returns the current release-version target for a release-local alias.
	AliasTarget func(*testing.T, catalog.Repository, string) catalog.ReleaseVersionID

	// AliasMovementCount returns the number of alias movement records.
	AliasMovementCount func(*testing.T, catalog.Repository) int

	// TombstoneVariant tombstones an image variant through provider-specific SQL.
	TombstoneVariant func(*testing.T, catalog.Repository, catalog.ImageVariantID)

	// TombstoneReleaseVersion tombstones a release version through provider-specific SQL.
	TombstoneReleaseVersion func(*testing.T, catalog.Repository, catalog.ReleaseVersionID)

	// TombstoneFormat tombstones an image format through provider-specific SQL.
	TombstoneFormat func(*testing.T, catalog.Repository, catalog.ImageVariantFormatID)

	// TombstoneIncusMaterialization tombstones an Incus materialization through provider-specific SQL.
	TombstoneIncusMaterialization func(*testing.T, catalog.Repository, catalog.IncusMaterializationID)
}

// RunCatalogRepositorySuite runs the shared catalog repository integration suite.
//
//nolint:funlen // Keeping the shared provider contract in one suite makes provider parity obvious.
func RunCatalogRepositorySuite(t *testing.T, harness Harness) {
	t.Helper()

	t.Run("jobs reject duplicate active publications only for the same variant identity", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		identity := testIdentity("2026.04.30-1", "x86_64")

		job, err := repo.CreatePublicationJob(ctx, testCreateJobInput("job_active_one", identity))
		require.NoError(t, err)
		assert.Equal(t, catalog.JobKindPublication, job.Kind)
		assert.Equal(t, catalog.JobQueued, job.State)
		assert.Equal(t, catalog.JobPhaseReceived, job.Phase)
		assert.Equal(t, identity, job.Identity)
		assert.Equal(t, 0, job.ProgressPercent)

		_, err = repo.CreatePublicationJob(ctx, testCreateJobInput("job_active_two", identity))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrActivePublication)

		otherArch := testIdentity("2026.04.30-1", "aarch64")
		_, err = repo.CreatePublicationJob(ctx, testCreateJobInput("job_active_arm64", otherArch))
		require.NoError(t, err)

		slashRelease := catalog.VariantIdentity{
			ReleaseName:  "a/b",
			Version:      "c",
			OS:           "ubuntu",
			Architecture: "x86_64",
			Variant:      "default",
		}
		slashVersion := catalog.VariantIdentity{
			ReleaseName:  "a",
			Version:      "b/c",
			OS:           "ubuntu",
			Architecture: "x86_64",
			Variant:      "default",
		}
		_, err = repo.CreatePublicationJob(ctx, testCreateJobInput("job_active_slash_release", slashRelease))
		require.NoError(t, err)
		_, err = repo.CreatePublicationJob(ctx, testCreateJobInput("job_active_slash_version", slashVersion))
		require.NoError(t, err)
	})

	t.Run("generic jobs can be looked up and listed independently of publication details", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		queued := createCatalogJob(t, repo, "job_generic_queued", testIdentity("2026.04.30-1", "x86_64"))
		running := createCatalogJob(t, repo, "job_generic_running", testIdentity("2026.04.30-2", "x86_64"))
		succeeded := createCatalogJob(t, repo, "job_generic_succeeded", testIdentity("2026.04.30-3", "x86_64"))
		failed := createCatalogJob(t, repo, "job_generic_failed", testIdentity("2026.04.30-4", "x86_64"))

		_, err := repo.SetJobState(ctx, catalog.SetJobStateInput{
			ID:              running.ID,
			State:           catalog.JobRunning,
			Phase:           catalog.JobPhaseValidating,
			ProgressPercent: 10,
			UpdatedAt:       testTime().Add(time.Minute),
		})
		require.NoError(t, err)
		_, err = repo.CompletePublication(
			ctx,
			testCompletePublicationInput(
				t,
				succeeded.ID,
				"img_generic_succeeded",
				succeeded.Identity,
				"generic_succeeded",
			),
		)
		require.NoError(t, err)
		_, err = repo.FailJob(ctx, catalog.FailJobInput{
			ID:             failed.ID,
			FailureMessage: "invalid metadata",
			FailedAt:       testTime().Add(2 * time.Minute),
		})
		require.NoError(t, err)

		generic, err := repo.GetJob(ctx, queued.ID)
		require.NoError(t, err)
		assert.Equal(t, queued.ID, generic.ID)
		assert.Equal(t, catalog.JobKindPublication, generic.Kind)
		assert.Equal(t, catalog.JobQueued, generic.State)
		assert.Equal(t, catalog.JobPhaseReceived, generic.Phase)

		jobs, err := repo.ListIncompleteJobs(ctx)
		require.NoError(t, err)
		require.Len(t, jobs, 2)
		assert.Equal(t, queued.ID, jobs[0].ID)
		assert.Equal(t, running.ID, jobs[1].ID)
	})

	t.Run("jobs record source artifacts and terminal state", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		job := createCatalogJob(t, repo, "job_progress", testIdentity("2026.04.30-1", "x86_64"))
		startedAt := testTime().Add(time.Minute)

		source, err := repo.RecordPublicationSourceArtifact(ctx, catalog.RecordPublicationSourceArtifactInput{
			JobID: job.ID,
			Source: catalog.AcceptedSourceArtifact{
				Format:         catalog.ImageFormatQCOW2,
				SourceFilename: "disk.qcow2",
				Location: catalog.SourceLocation{
					Kind:  catalog.SourceLocationPendingImage,
					Value: "ingress/jobs/job_progress/source.qcow2",
				},
				SourceSHA256: mustCatalogDigest(t, "disk"),
				SizeBytes:    456,
			},
		})
		require.NoError(t, err)
		assert.Equal(t, catalog.ImageFormatQCOW2, source.Format)

		updated, err := repo.SetJobState(ctx, catalog.SetJobStateInput{
			ID:              job.ID,
			State:           catalog.JobRunning,
			Phase:           catalog.JobPhaseValidating,
			ProgressPercent: 25,
			UpdatedAt:       startedAt,
			StartedAt:       &startedAt,
		})
		require.NoError(t, err)
		assert.Equal(t, catalog.JobRunning, updated.State)
		assert.Equal(t, catalog.JobPhaseValidating, updated.Phase)
		assert.Equal(t, 25, updated.ProgressPercent)
		require.NotNil(t, updated.StartedAt)
		assert.True(t, updated.StartedAt.Equal(startedAt))
		withSources, err := repo.GetPublicationJob(ctx, job.ID)
		require.NoError(t, err)
		require.Len(t, withSources.Sources, 1)

		failedAt := testTime().Add(2 * time.Minute)
		failed, err := repo.FailJob(ctx, catalog.FailJobInput{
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

	t.Run("jobs create with accepted source artifact atomically", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		identity := testIdentity("2026.04.30-atomic", "x86_64")
		createInput := testCreateJobInput("job_atomic_upload", identity)
		sourceInput := testRecordPublicationSourceArtifactInput(t, createInput.ID)

		job, err := repo.CreatePublicationJobWithSource(ctx, catalog.CreatePublicationJobWithSourceInput{
			Job:    createInput,
			Source: sourceInput.Source,
		})

		require.NoError(t, err)
		assert.Equal(t, createInput.ID, job.ID)
		assert.Equal(t, catalog.JobQueued, job.State)
		assert.Equal(t, catalog.JobPhaseReceived, job.Phase)
		require.Len(t, job.Sources, 1)
		assert.Equal(t, sourceInput.Source, job.Sources[0])

		found, err := repo.GetPublicationJob(ctx, createInput.ID)
		require.NoError(t, err)
		require.Len(t, found.Sources, 1)
		assert.Equal(t, sourceInput.Source, found.Sources[0])

		_, err = repo.CreatePublicationJobWithSource(ctx, catalog.CreatePublicationJobWithSourceInput{
			Job:    testCreateJobInput("job_atomic_duplicate", identity),
			Source: testRecordPublicationSourceArtifactInput(t, "job_atomic_duplicate").Source,
		})
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrActivePublication)

		_, err = repo.GetPublicationJob(ctx, "job_atomic_duplicate")
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrNotFound)
	})

	t.Run("missing records return not found", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()

		_, err := repo.GetPublicationJob(ctx, catalog.JobID("missing_job"))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrNotFound)

		_, err = repo.GetImageVariant(ctx, catalog.ImageVariantID("missing_image"))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrNotFound)

		_, err = repo.RecordPublicationSourceArtifact(ctx, testRecordPublicationSourceArtifactInput(t, "missing_job"))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrNotFound)
	})

	t.Run("lists only incomplete publication jobs", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		received := createCatalogJob(t, repo, "job_received", testIdentity("2026.04.30-1", "x86_64"))
		validating := createCatalogJob(t, repo, "job_validating", testIdentity("2026.04.30-2", "x86_64"))
		published := createCatalogJob(t, repo, "job_published", testIdentity("2026.04.30-3", "x86_64"))
		failed := createCatalogJob(t, repo, "job_failed", testIdentity("2026.04.30-4", "x86_64"))

		_, err := repo.SetJobState(ctx, catalog.SetJobStateInput{
			ID:              validating.ID,
			State:           catalog.JobRunning,
			Phase:           catalog.JobPhaseValidating,
			ProgressPercent: 10,
			UpdatedAt:       testTime().Add(time.Minute),
		})
		require.NoError(t, err)
		_, err = repo.SetJobState(ctx, catalog.SetJobStateInput{
			ID:              published.ID,
			State:           catalog.JobRunning,
			Phase:           catalog.JobPhasePublishing,
			ProgressPercent: 90,
			UpdatedAt:       testTime().Add(2 * time.Minute),
		})
		require.NoError(t, err)
		_, err = repo.CompletePublication(
			ctx,
			testCompletePublicationInput(t, published.ID, "img_published", published.Identity, "published"),
		)
		require.NoError(t, err)
		_, err = repo.FailJob(ctx, catalog.FailJobInput{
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

	t.Run("terminal jobs cannot be rewound or receive source artifacts", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		published := createCatalogJob(t, repo, "job_published_terminal", testIdentity("2026.04.30-1", "x86_64"))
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

		_, err = repo.SetJobState(ctx, catalog.SetJobStateInput{
			ID:              published.ID,
			State:           catalog.JobRunning,
			Phase:           catalog.JobPhasePublishing,
			ProgressPercent: 50,
			UpdatedAt:       testTime().Add(time.Minute),
		})
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrConflict)

		_, err = repo.RecordPublicationSourceArtifact(ctx, testRecordPublicationSourceArtifactInput(t, published.ID))
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrConflict)
	})

	t.Run("complete publication commits visible catalog state", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		identity := testIdentity("2026.04.30-1", "x86_64")
		createCatalogJob(t, repo, "job_publish", identity)
		input := testCompletePublicationInput(t, "job_publish", "img_publish", identity, "publish")

		variant, err := repo.CompletePublication(ctx, input)

		require.NoError(t, err)
		assert.Equal(t, catalog.ImageVariantID("img_publish"), variant.ID)
		assert.Equal(t, identity, variant.Identity)
		assert.Equal(t, input.ReleaseVersion.ID, variant.ReleaseVersionID)
		require.Len(t, variant.Formats, 1)
		assert.Equal(t, catalog.ImageFormatQCOW2, variant.Formats[0].Format)
		require.Len(t, variant.IncusMaterializations, 1)
		require.Len(t, variant.Aliases, 2)
		assert.ElementsMatch(t, []string{"ubuntu-base/2026.04.30-1", "ubuntu-base/stable"}, aliasNames(variant.Aliases))

		job, err := repo.GetPublicationJob(ctx, "job_publish")
		require.NoError(t, err)
		assert.Equal(t, catalog.JobSucceeded, job.State)
		assert.Equal(t, catalog.JobPhasePublished, job.Phase)
		assert.Equal(t, catalog.ImageVariantID("img_publish"), job.ImageVariantID)
		assert.Equal(t, input.Format.ID, job.ImageFormatID)
		assert.Equal(t, 100, job.ProgressPercent)

		assert.Equal(t, input.ReleaseVersion.ID, harness.AliasTarget(t, repo, "stable"))
		assert.Equal(t, 2, harness.AliasMovementCount(t, repo))

		projections, err := repo.ListPublishedProjectionImages(ctx)
		require.NoError(t, err)
		require.Len(t, projections, 1)
		projection := projections[0]
		assert.Equal(t, variant.ID, projection.Image.ID)
		assert.Equal(t, variant.Formats[0].ID, projection.Format.ID)
		assert.Equal(t, variant.IncusMaterializations[0].ID, projection.IncusMaterialization.ID)
		assert.ElementsMatch(t, aliasNames(variant.Aliases), aliasNames(projection.Aliases))
		require.Len(t, projection.Image.Formats, 1)
		assert.Equal(t, projection.Format.ID, projection.Image.Formats[0].ID)
		require.Len(t, projection.Image.IncusMaterializations, 1)
		assert.Equal(t, projection.IncusMaterialization.ID, projection.Image.IncusMaterializations[0].ID)
		assert.Empty(t, projection.Image.Aliases)
	})

	t.Run("qcow2-only publication creates downloadable format without Incus projection", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		identity := testIdentity("2026.04.30-direct", "x86_64")
		createCatalogJob(t, repo, "job_direct", identity)
		input := testCompletePublicationInput(t, "job_direct", "img_direct", identity, "direct")
		input.IncusMaterialization = nil

		variant, err := repo.CompletePublication(ctx, input)

		require.NoError(t, err)
		require.Len(t, variant.Formats, 1)
		assert.Equal(t, catalog.ImageFormatQCOW2, variant.Formats[0].Format)
		assert.Empty(t, variant.IncusMaterializations)

		projections, err := repo.ListPublishedProjectionImages(ctx)
		require.NoError(t, err)
		assert.Empty(t, projections)

		createCatalogJob(t, repo, "job_direct_retry", identity)
		retry := input
		retry.JobID = "job_direct_retry"
		retry.CompletedAt = input.CompletedAt.Add(time.Minute)
		retried, err := repo.CompletePublication(ctx, retry)
		require.NoError(t, err)
		assert.Equal(t, variant.ID, retried.ID)
		assert.Empty(t, retried.IncusMaterializations)

		createCatalogJob(t, repo, "job_direct_materialize", identity)
		materialize := testCompletePublicationInput(t, "job_direct_materialize", "img_direct", identity, "direct")
		_, err = repo.CompletePublication(ctx, materialize)
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrConflict)
	})

	t.Run("same logical version accepts another architecture variant", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		amd64 := testIdentity("2026.04.30-1", "x86_64")
		arm64 := testIdentity("2026.04.30-1", "aarch64")
		createCatalogJob(t, repo, "job_amd64", amd64)
		amd64Input := testCompletePublicationInput(t, "job_amd64", "img_amd64", amd64, "amd64")
		_, err := repo.CompletePublication(ctx, amd64Input)
		require.NoError(t, err)
		createCatalogJob(t, repo, "job_arm64", arm64)
		arm64Input := testCompletePublicationInput(t, "job_arm64", "img_arm64", arm64, "arm64")

		variant, err := repo.CompletePublication(ctx, arm64Input)

		require.NoError(t, err)
		assert.Equal(t, catalog.ImageVariantID("img_arm64"), variant.ID)
		assert.Equal(t, amd64Input.ReleaseVersion.ID, arm64Input.ReleaseVersion.ID)
		assert.Equal(
			t,
			2,
			harness.AliasMovementCount(t, repo),
			"same release-version aliases should not move per variant",
		)
	})

	t.Run("complete publication is idempotent for identical variant metadata and qcow2 format", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		identity := testIdentity("2026.04.30-1", "x86_64")
		createCatalogJob(t, repo, "job_publish", identity)
		input := testCompletePublicationInput(t, "job_publish", "img_publish", identity, "publish")
		_, err := repo.CompletePublication(ctx, input)
		require.NoError(t, err)

		createCatalogJob(t, repo, "job_publish_retry", identity)
		retry := input
		retry.JobID = "job_publish_retry"
		retry.CompletedAt = input.CompletedAt.Add(time.Minute)

		variant, err := repo.CompletePublication(ctx, retry)

		require.NoError(t, err)
		assert.Equal(t, catalog.ImageVariantID("img_publish"), variant.ID)
		assert.Equal(t, 2, harness.AliasMovementCount(t, repo))
	})

	t.Run("complete publication detects conflicts", func(t *testing.T) {
		tests := []struct {
			name string
			run  func(t *testing.T, repo catalog.Repository)
		}{
			{
				name: "different content for existing identity",
				run: func(t *testing.T, repo catalog.Repository) {
					identity := testIdentity("2026.04.30-1", "x86_64")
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
				name: "direct-only retry of incus-materialized format",
				run: func(t *testing.T, repo catalog.Repository) {
					identity := testIdentity("2026.04.30-1", "x86_64")
					createCatalogJob(t, repo, "job_original", identity)
					original := testCompletePublicationInput(t, "job_original", "img_original", identity, "original")
					_, err := repo.CompletePublication(context.Background(), original)
					require.NoError(t, err)
					createCatalogJob(t, repo, "job_direct_conflict", identity)
					directOnly := original
					directOnly.JobID = "job_direct_conflict"
					directOnly.IncusMaterialization = nil

					_, err = repo.CompletePublication(context.Background(), directOnly)

					require.Error(t, err)
					assert.ErrorIs(t, err, catalog.ErrConflict)
				},
			},
			{
				name: "duplicate cas digest with conflicting metadata",
				run: func(t *testing.T, repo catalog.Repository) {
					identity := testIdentity("2026.04.30-1", "x86_64")
					createCatalogJob(t, repo, "job_duplicate_cas", identity)
					input := testCompletePublicationInput(
						t,
						"job_duplicate_cas",
						"img_duplicate_cas",
						identity,
						"duplicate_cas",
					)
					input.IncusMaterialization.MetadataBlobDigest = input.Format.BlobDigest
					input.IncusMaterialization.MetadataCASPath = input.Format.CASPath
					input.IncusMaterialization.MetadataSizeBytes = input.Format.SizeBytes + 1

					_, err := repo.CompletePublication(context.Background(), input)

					require.Error(t, err)
					assert.ErrorIs(t, err, catalog.ErrConflict)
				},
			},
			{
				name: "different immutable variant metadata for existing identity",
				run: func(t *testing.T, repo catalog.Repository) {
					identity := testIdentity("2026.04.30-1", "x86_64")
					original := testCompletePublicationInput(t, "job_original", "img_original", identity, "original")
					createCatalogJob(t, repo, "job_original", identity)
					_, err := repo.CompletePublication(context.Background(), original)
					require.NoError(t, err)
					createCatalogJob(t, repo, "job_conflict", identity)
					conflict := original
					conflict.JobID = "job_conflict"
					conflict.Variant.Description = "changed description"

					_, err = repo.CompletePublication(context.Background(), conflict)

					require.Error(t, err)
					require.ErrorIs(t, err, catalog.ErrConflict)
				},
			},
			{
				name: "tombstoned variant identity reuse",
				run: func(t *testing.T, repo catalog.Repository) {
					identity := testIdentity("2026.04.30-1", "x86_64")
					createCatalogJob(t, repo, "job_original", identity)
					_, err := repo.CompletePublication(
						context.Background(),
						testCompletePublicationInput(t, "job_original", "img_original", identity, "original"),
					)
					require.NoError(t, err)
					harness.TombstoneVariant(t, repo, "img_original")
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
					firstIdentity := testIdentity("2026.04.30-1", "x86_64")
					createCatalogJob(t, repo, "job_first", firstIdentity)
					_, err := repo.CompletePublication(
						context.Background(),
						testCompletePublicationInput(t, "job_first", "img_first", firstIdentity, "first"),
					)
					require.NoError(t, err)

					secondIdentity := testIdentity("2026.04.30-2", "x86_64")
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

	t.Run("aliases move once per logical release version", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		publishVariant(t, repo, "job_v1_amd64", "img_v1_amd64", testIdentity("2026.04.30-1", "x86_64"), "v1_amd64")
		publishVariant(t, repo, "job_v1_arm64", "img_v1_arm64", testIdentity("2026.04.30-1", "aarch64"), "v1_arm64")
		assert.Equal(t, 2, harness.AliasMovementCount(t, repo))

		v2 := publishVariant(
			t,
			repo,
			"job_v2_amd64",
			"img_v2_amd64",
			testIdentity("2026.04.30-2", "x86_64"),
			"v2_amd64",
		)
		publishVariant(t, repo, "job_v2_arm64", "img_v2_arm64", testIdentity("2026.04.30-2", "aarch64"), "v2_arm64")

		assert.Equal(t, v2.ReleaseVersionID, harness.AliasTarget(t, repo, "stable"))
		assert.Equal(t, 4, harness.AliasMovementCount(t, repo))

		projections, err := repo.ListPublishedProjectionImages(ctx)
		require.NoError(t, err)
		require.Len(t, projections, 4)
		stableVariants := projectionVariantsWithAlias(projections, "ubuntu-base/stable")
		assert.ElementsMatch(t, []catalog.ImageVariantID{"img_v2_amd64", "img_v2_arm64"}, stableVariants)
	})

	t.Run("two versions with two architecture variants produce four projection rows", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		publishVariant(t, repo, "job_v1_amd64", "img_v1_amd64", testIdentity("2026.04.30-1", "x86_64"), "v1_amd64")
		publishVariant(t, repo, "job_v1_arm64", "img_v1_arm64", testIdentity("2026.04.30-1", "aarch64"), "v1_arm64")
		publishVariant(t, repo, "job_v2_amd64", "img_v2_amd64", testIdentity("2026.04.30-2", "x86_64"), "v2_amd64")
		publishVariant(t, repo, "job_v2_arm64", "img_v2_arm64", testIdentity("2026.04.30-2", "aarch64"), "v2_arm64")

		projections, err := repo.ListPublishedProjectionImages(ctx)

		require.NoError(t, err)
		require.Len(t, projections, 4)
		assert.ElementsMatch(t, []catalog.ImageVariantID{
			"img_v1_amd64",
			"img_v1_arm64",
			"img_v2_amd64",
			"img_v2_arm64",
		}, projectionVariantIDs(projections))
	})

	t.Run("projection suppresses shared aliases for colliding Incus architecture variants", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		publishVariant(t, repo, "job_generic", "img_generic", testIdentity("2026.04.30-1", "x86_64"), "generic")
		colliding := testIdentity("2026.04.30-1", "x86_64-v2")
		publishVariant(t, repo, "job_v2", "img_v2", colliding, "v2")

		projections, err := repo.ListPublishedProjectionImages(ctx)

		require.NoError(t, err)
		require.Len(t, projections, 2)
		for _, projection := range projections {
			assert.Empty(t, projection.Aliases)
		}
	})

	t.Run("projection hides tombstoned variants, formats, materializations, and release versions", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		visible := publishVariant(
			t,
			repo,
			"job_visible",
			"img_visible",
			testIdentity("2026.04.30-1", "x86_64"),
			"visible",
		)
		tombstonedVariant := publishVariant(
			t,
			repo,
			"job_tombstoned_variant",
			"img_tombstoned_variant",
			testIdentity("2026.04.30-2", "x86_64"),
			"tombstoned_variant",
		)
		tombstonedVersion := publishVariant(
			t,
			repo,
			"job_tombstoned_version",
			"img_tombstoned_version",
			testIdentity("2026.04.30-3", "x86_64"),
			"tombstoned_version",
		)
		tombstonedFormat := publishVariant(
			t,
			repo,
			"job_tombstoned_format",
			"img_tombstoned_format",
			testIdentity("2026.04.30-4", "x86_64"),
			"tombstoned_format",
		)
		tombstonedMaterialization := publishVariant(
			t,
			repo,
			"job_tombstoned_materialization",
			"img_tombstoned_materialization",
			testIdentity("2026.04.30-5", "x86_64"),
			"tombstoned_materialization",
		)
		harness.TombstoneVariant(t, repo, tombstonedVariant.ID)
		harness.TombstoneReleaseVersion(t, repo, tombstonedVersion.ReleaseVersionID)
		harness.TombstoneFormat(t, repo, tombstonedFormat.Formats[0].ID)
		harness.TombstoneIncusMaterialization(t, repo, tombstonedMaterialization.IncusMaterializations[0].ID)

		projections, err := repo.ListPublishedProjectionImages(ctx)

		require.NoError(t, err)
		require.Len(t, projections, 1)
		assert.Equal(t, visible.ID, projections[0].Image.ID)
	})
}

func createCatalogJob(
	t *testing.T,
	repo catalog.Repository,
	id catalog.JobID,
	identity catalog.VariantIdentity,
) catalog.PublicationJob {
	t.Helper()

	job, err := repo.CreatePublicationJob(context.Background(), testCreateJobInput(id, identity))
	require.NoError(t, err)

	return job
}

func publishVariant(
	t *testing.T,
	repo catalog.Repository,
	jobID catalog.JobID,
	variantID catalog.ImageVariantID,
	identity catalog.VariantIdentity,
	seed string,
) catalog.ImageVariant {
	t.Helper()

	createCatalogJob(t, repo, jobID, identity)
	variant, err := repo.CompletePublication(
		context.Background(),
		testCompletePublicationInput(t, jobID, variantID, identity, seed),
	)
	require.NoError(t, err)

	return variant
}

func testCreateJobInput(id catalog.JobID, identity catalog.VariantIdentity) catalog.CreatePublicationJobInput {
	return catalog.CreatePublicationJobInput{
		ID:                  id,
		Identity:            identity,
		Format:              catalog.ImageFormatQCOW2,
		PublishMetadataJSON: `{"release":"ubuntu-base"}`,
		CreatedAt:           testTime(),
	}
}

func testRecordPublicationSourceArtifactInput(
	t *testing.T,
	jobID catalog.JobID,
) catalog.RecordPublicationSourceArtifactInput {
	t.Helper()

	return catalog.RecordPublicationSourceArtifactInput{
		JobID: jobID,
		Source: catalog.AcceptedSourceArtifact{
			Format:         catalog.ImageFormatQCOW2,
			SourceFilename: "disk.qcow2",
			Location: catalog.SourceLocation{
				Kind:  catalog.SourceLocationPendingImage,
				Value: "ingress/jobs/" + string(jobID) + "/source.qcow2",
			},
			SourceSHA256: mustCatalogDigest(t, "disk"),
			SizeBytes:    456,
		},
	}
}

func testIdentity(version string, architecture string) catalog.VariantIdentity {
	return catalog.VariantIdentity{
		ReleaseName:  "ubuntu-base",
		Version:      version,
		OS:           "ubuntu",
		Architecture: architecture,
		Variant:      "default",
	}
}

func testTime() time.Time {
	return time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
}

func testCompletePublicationInput(
	t *testing.T,
	jobID catalog.JobID,
	variantID catalog.ImageVariantID,
	identity catalog.VariantIdentity,
	seed string,
) catalog.CompletePublicationInput {
	t.Helper()

	metadataDigest := mustCatalogDigest(t, seed+"metadata")
	diskDigest := mustCatalogDigest(t, seed+"disk")
	metadataPath, err := catalog.CASPathForDigest(metadataDigest)
	require.NoError(t, err)
	diskPath, err := catalog.CASPathForDigest(diskDigest)
	require.NoError(t, err)

	release := catalog.Release{
		ID:          catalog.ReleaseID("rel_" + stableKey(identity.ReleaseName)),
		Name:        identity.ReleaseName,
		Title:       "Ubuntu Base",
		Description: "Ubuntu base VM release line",
	}
	releaseVersion := catalog.ReleaseVersion{
		ID:        catalog.ReleaseVersionID("rv_" + stableKey(identity.ReleaseName+"_"+identity.Version)),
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
			ID:             catalog.ImageVariantFormatID("fmt_" + stableKey(seed)),
			ImageVariantID: variantID,
			Format:         catalog.ImageFormatQCOW2,
			BlobDigest:     diskDigest,
			SourceSHA256:   diskDigest,
			SourceFilename: "disk.qcow2",
			SizeBytes:      456,
			CASPath:        diskPath,
		},
		IncusMaterialization: &catalog.IncusMaterialization{
			ID:                        catalog.IncusMaterializationID("incus_" + stableKey(seed)),
			ImageFormatID:             catalog.ImageVariantFormatID("fmt_" + stableKey(seed)),
			MetadataBlobDigest:        metadataDigest,
			MetadataSourceSHA256:      metadataDigest,
			MetadataSizeBytes:         123,
			MetadataCASPath:           metadataPath,
			SimplestreamsArchitecture: simplestreamsArchitecture(identity.Architecture),
			SimplestreamsSerial:       "20260430_1",
			SimplestreamsProductKey:   productKey(identity),
			IncusFingerprint:          mustFingerprint(t, seed),
		},
		Aliases: []catalog.AliasAssignment{
			{Name: identity.VersionAlias(), Type: catalog.AliasVersion, MovementID: "move_" + seed + "_version"},
			{Name: "stable", Type: catalog.AliasMutable, MovementID: "move_" + seed + "_stable"},
		},
		CompletedAt: testTime(),
	}
}

func simplestreamsArchitecture(architecture string) string {
	switch architecture {
	case "aarch64":
		return "arm64"
	case "x86_64", "x86_64-v2":
		return "amd64"
	default:
		return architecture
	}
}

func productKey(identity catalog.VariantIdentity) string {
	return "imgsrv:" + identity.ReleaseName + ":" + identity.Version + ":" +
		identity.OS + ":" + identity.Architecture + ":" + identity.Variant
}

func aliasNames(aliases []catalog.Alias) []string {
	names := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		names = append(names, alias.Name)
	}

	return names
}

func projectionVariantIDs(projections []catalog.ProjectionImage) []catalog.ImageVariantID {
	ids := make([]catalog.ImageVariantID, 0, len(projections))
	for _, projection := range projections {
		ids = append(ids, projection.Image.ID)
	}

	return ids
}

func projectionVariantsWithAlias(
	projections []catalog.ProjectionImage,
	name string,
) []catalog.ImageVariantID {
	var ids []catalog.ImageVariantID
	for _, projection := range projections {
		for _, alias := range projection.Aliases {
			if alias.Name == name {
				ids = append(ids, projection.Image.ID)
			}
		}
	}

	return ids
}

func stableKey(value string) string {
	return regexp.MustCompile(`[^a-zA-Z0-9]+`).ReplaceAllString(value, "_")
}

func mustCatalogDigest(t *testing.T, content string) storage.Digest {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	digest, err := storage.ParseSHA256Digest(hex.EncodeToString(sum[:]))
	require.NoError(t, err)

	return digest
}

func mustFingerprint(t *testing.T, content string) string {
	t.Helper()

	sum := sha256.Sum256([]byte("fingerprint:" + content))

	return hex.EncodeToString(sum[:])
}
