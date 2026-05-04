//nolint:mnd // Shared integration fixtures use fixed sizes, counts, and progress values.
package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

// IntakeRepository is the combined repository surface needed by intake store contracts.
type IntakeRepository interface {
	catalog.Repository
	intake.Repository
}

// IntakeHarness provides provider-specific setup for intake repository integration tests.
type IntakeHarness struct {
	// NewRepository returns a fresh repository for one test.
	NewRepository func(*testing.T) IntakeRepository
}

// RunIntakeRepositorySuite runs the shared upload-session repository integration suite.
//
//nolint:funlen,mnd // Shared integration fixtures use fixed timestamps and sizes.
func RunIntakeRepositorySuite(t *testing.T, harness IntakeHarness) {
	t.Helper()

	t.Run("get upload session returns durable intent", func(t *testing.T) {
		repo := harness.NewRepository(t)
		session := createUploadSession(t, repo, "upl_get", "2026.04.30-get")

		found, err := repo.GetUploadSession(context.Background(), session.ID)

		require.NoError(t, err)
		assert.Equal(t, session, found)
	})

	t.Run("claim creates publication job and accepted source artifact atomically", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		session := createUploadSession(t, repo, "upl_claim_atomic", "2026.04.30-claim")
		_, err := repo.MarkUploadSessionFinished(ctx, intake.MarkUploadSessionFinishedInput{
			ID:         session.ID,
			FinishedAt: testTime().Add(time.Minute),
		})
		require.NoError(t, err)
		_, err = repo.BeginUploadSessionClaim(ctx, intake.BeginUploadSessionClaimInput{
			ID:         session.ID,
			ClaimingAt: testTime().Add(2 * time.Minute),
		})
		require.NoError(t, err)

		jobInput := createJobInputFromSession("job_claim_atomic", session, testTime().Add(3*time.Minute))
		source := testAcceptedSourceArtifact(t, jobInput.ID)
		job, err := repo.ClaimUploadSessionWithJobAndSource(ctx, intake.ClaimUploadSessionWithJobAndSourceInput{
			SessionID: session.ID,
			Job:       jobInput,
			Source:    source,
			ClaimedAt: testTime().Add(3 * time.Minute),
		})

		require.NoError(t, err)
		assert.Equal(t, jobInput.ID, job.ID)
		assert.Equal(t, catalog.JobQueued, job.State)
		require.Len(t, job.Sources, 1)
		assert.Equal(t, source, job.Sources[0])

		found, err := repo.GetPublicationJob(ctx, jobInput.ID)
		require.NoError(t, err)
		require.Len(t, found.Sources, 1)
		assert.Equal(t, source, found.Sources[0])

		_, err = repo.BeginUploadSessionClaim(ctx, intake.BeginUploadSessionClaimInput{
			ID:         session.ID,
			ClaimingAt: testTime().Add(4 * time.Minute),
		})
		require.Error(t, err)
		require.ErrorIs(t, err, intake.ErrConflict)
	})

	t.Run("active publication conflict leaves duplicate claim without a job", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		first := createClaimingUploadSession(t, repo, "upl_active_first", "2026.04.30-active")
		second := createClaimingUploadSession(t, repo, "upl_active_second", "2026.04.30-active")

		_, err := repo.ClaimUploadSessionWithJobAndSource(ctx, intake.ClaimUploadSessionWithJobAndSourceInput{
			SessionID: first.ID,
			Job:       createJobInputFromSession("job_active_first", first, testTime().Add(3*time.Minute)),
			Source:    testAcceptedSourceArtifact(t, "job_active_first"),
			ClaimedAt: testTime().Add(3 * time.Minute),
		})
		require.NoError(t, err)

		_, err = repo.ClaimUploadSessionWithJobAndSource(ctx, intake.ClaimUploadSessionWithJobAndSourceInput{
			SessionID: second.ID,
			Job:       createJobInputFromSession("job_active_second", second, testTime().Add(4*time.Minute)),
			Source:    testAcceptedSourceArtifact(t, "job_active_second"),
			ClaimedAt: testTime().Add(4 * time.Minute),
		})

		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrActivePublication)
		_, err = repo.GetPublicationJob(ctx, "job_active_second")
		require.Error(t, err)
		require.ErrorIs(t, err, catalog.ErrNotFound)
	})

	t.Run("abandoned sessions cannot be claimed", func(t *testing.T) {
		repo := harness.NewRepository(t)
		ctx := context.Background()
		session := createUploadSession(t, repo, "upl_abandoned", "2026.04.30-abandoned")

		abandoned, err := repo.AbandonUploadSession(ctx, intake.AbandonUploadSessionInput{
			ID:          session.ID,
			AbandonedAt: testTime().Add(time.Minute),
		})
		require.NoError(t, err)
		assert.Equal(t, intake.UploadSessionAbandoned, abandoned.State)

		_, err = repo.BeginUploadSessionClaim(ctx, intake.BeginUploadSessionClaimInput{
			ID:         session.ID,
			ClaimingAt: testTime().Add(2 * time.Minute),
		})
		require.Error(t, err)
		require.ErrorIs(t, err, intake.ErrConflict)
	})

	t.Run(
		"list reconcilable sessions includes finished claiming tus uploading and expired uploads",
		func(t *testing.T) {
			repo := harness.NewRepository(t)
			ctx := context.Background()
			now := testTime().Add(10 * time.Minute)
			expired := createUploadSessionWithExpiry(
				t,
				repo,
				"upl_expired",
				"2026.04.30-expired",
				now.Add(-time.Minute),
			)
			tusUploading := createUploadSessionWithBackendAndExpiry(
				t,
				repo,
				"upl_tus_uploading",
				"2026.04.30-tus-uploading",
				intake.UploadBackendTus,
				now.Add(time.Hour),
			)
			unexpired := createUploadSessionWithExpiry(
				t,
				repo,
				"upl_unexpired",
				"2026.04.30-unexpired",
				now.Add(time.Hour),
			)
			finished := createUploadSession(t, repo, "upl_finished", "2026.04.30-finished")
			claiming := createClaimingUploadSession(t, repo, "upl_claiming", "2026.04.30-claiming")
			abandoned := createUploadSession(t, repo, "upl_reconcile_abandoned", "2026.04.30-reconcile-abandoned")
			_, err := repo.MarkUploadSessionFinished(ctx, intake.MarkUploadSessionFinishedInput{
				ID:         finished.ID,
				FinishedAt: testTime().Add(time.Minute),
			})
			require.NoError(t, err)
			_, err = repo.AbandonUploadSession(ctx, intake.AbandonUploadSessionInput{
				ID:          abandoned.ID,
				AbandonedAt: testTime().Add(time.Minute),
			})
			require.NoError(t, err)
			_ = unexpired

			sessions, err := repo.ListReconcilableUploadSessions(ctx, now)

			require.NoError(t, err)
			assert.ElementsMatch(t,
				[]intake.UploadSessionID{expired.ID, tusUploading.ID, finished.ID, claiming.ID},
				uploadSessionIDs(sessions),
			)
		},
	)
}

func createClaimingUploadSession(
	t *testing.T,
	repo intake.Repository,
	id intake.UploadSessionID,
	version string,
) intake.UploadSession {
	t.Helper()

	session := createUploadSession(t, repo, id, version)
	ctx := context.Background()
	_, err := repo.MarkUploadSessionFinished(ctx, intake.MarkUploadSessionFinishedInput{
		ID:         session.ID,
		FinishedAt: testTime().Add(time.Minute),
	})
	require.NoError(t, err)
	claiming, err := repo.BeginUploadSessionClaim(ctx, intake.BeginUploadSessionClaimInput{
		ID:         session.ID,
		ClaimingAt: testTime().Add(2 * time.Minute),
	})
	require.NoError(t, err)

	return claiming
}

func createUploadSession(
	t *testing.T,
	repo intake.Repository,
	id intake.UploadSessionID,
	version string,
) intake.UploadSession {
	t.Helper()

	return createUploadSessionWithExpiry(t, repo, id, version, testTime().Add(time.Hour))
}

func createUploadSessionWithExpiry(
	t *testing.T,
	repo intake.Repository,
	id intake.UploadSessionID,
	version string,
	expiresAt time.Time,
) intake.UploadSession {
	t.Helper()

	return createUploadSessionWithBackendAndExpiry(t, repo, id, version, intake.UploadBackendMultipart, expiresAt)
}

func createUploadSessionWithBackendAndExpiry(
	t *testing.T,
	repo intake.Repository,
	id intake.UploadSessionID,
	version string,
	backendKind intake.UploadBackendKind,
	expiresAt time.Time,
) intake.UploadSession {
	t.Helper()

	session, err := repo.CreateUploadSession(context.Background(), intake.CreateUploadSessionInput{
		ID: id,
		BackendRef: intake.UploadBackendRef{
			Kind: backendKind,
			ID:   string(id),
		},
		Intent: intake.PublicationIntent{
			Identity:            testIdentity(version, "x86_64"),
			Format:              catalog.ImageFormatQCOW2,
			PublishMetadataJSON: `{"release":"ubuntu-base"}`,
		},
		ExpiresAt: expiresAt,
		CreatedAt: testTime(),
	})
	require.NoError(t, err)

	return session
}

func createJobInputFromSession(
	id catalog.JobID,
	session intake.UploadSession,
	createdAt time.Time,
) catalog.CreatePublicationJobInput {
	return catalog.CreatePublicationJobInput{
		ID:                  id,
		Identity:            session.Intent.Identity,
		Format:              session.Intent.Format,
		PublishMetadataJSON: session.Intent.PublishMetadataJSON,
		CreatedAt:           createdAt,
	}
}

func testAcceptedSourceArtifact(t *testing.T, jobID catalog.JobID) catalog.AcceptedSourceArtifact {
	t.Helper()

	return catalog.AcceptedSourceArtifact{
		Format:         catalog.ImageFormatQCOW2,
		SourceFilename: "disk.qcow2",
		Location: catalog.SourceLocation{
			Kind:  catalog.SourceLocationPendingImage,
			Value: "ingress/jobs/" + string(jobID) + "/source.qcow2",
		},
		SourceSHA256: mustCatalogDigest(t, string(jobID)+"disk"),
		SizeBytes:    456,
	}
}

func uploadSessionIDs(sessions []intake.UploadSession) []intake.UploadSessionID {
	ids := make([]intake.UploadSessionID, 0, len(sessions))
	for _, session := range sessions {
		ids = append(ids, session.ID)
	}

	return ids
}
