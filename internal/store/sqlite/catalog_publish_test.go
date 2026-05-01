package sqlite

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

func TestCompletePublicationCommitsCatalogAtomically(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	identity := testIdentity("2026.04.30-1")
	createCatalogJob(t, store, "job_publish", identity)
	input := testCompletePublicationInput(t, "job_publish", "img_publish", identity, "publish")

	image, err := store.CompletePublication(ctx, input)

	require.NoError(t, err)
	assert.Equal(t, catalog.ImageID("img_publish"), image.ID)
	assert.Equal(t, identity, image.Identity)
	require.Len(t, image.Artifacts, 2)
	require.Len(t, image.Aliases, 2)

	job, err := store.GetPublicationJob(ctx, "job_publish")
	require.NoError(t, err)
	assert.Equal(t, catalog.JobPublished, job.State)
	assert.Equal(t, catalog.ImageID("img_publish"), job.ImageID)
	assert.Equal(t, 100, job.ProgressPercent)

	assertAliasMovementCount(t, store, 2)
}

func TestCompletePublicationIsIdempotentForExistingContent(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	identity := testIdentity("2026.04.30-1")
	createCatalogJob(t, store, "job_publish", identity)
	input := testCompletePublicationInput(t, "job_publish", "img_publish", identity, "publish")
	_, err := store.CompletePublication(ctx, input)
	require.NoError(t, err)

	createCatalogJob(t, store, "job_publish_retry", identity)
	retry := input
	retry.JobID = "job_publish_retry"
	retry.CompletedAt = input.CompletedAt.Add(time.Minute)

	image, err := store.CompletePublication(ctx, retry)

	require.NoError(t, err)
	assert.Equal(t, catalog.ImageID("img_publish"), image.ID)
	assertAliasMovementCount(t, store, 2)
}

func TestCompletePublicationRejectsPublishedJobReplay(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	firstIdentity := testIdentity("2026.04.30-1")
	createCatalogJob(t, store, "job_first", firstIdentity)
	first := testCompletePublicationInput(t, "job_first", "img_first", firstIdentity, "first")
	_, err := store.CompletePublication(ctx, first)
	require.NoError(t, err)

	secondIdentity := testIdentity("2026.04.30-2")
	createCatalogJob(t, store, "job_second", secondIdentity)
	second := testCompletePublicationInput(t, "job_second", "img_second", secondIdentity, "second")
	_, err = store.CompletePublication(ctx, second)
	require.NoError(t, err)

	_, err = store.CompletePublication(ctx, first)

	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrConflict)
	assertAliasTarget(t, store, "ubuntu-base/stable", "img_second")
	assertAliasMovementCount(t, store, 4)
}

func TestCompletePublicationAppliesAliasesForExistingContent(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	firstIdentity := testIdentity("2026.04.30-1")
	createCatalogJob(t, store, "job_first", firstIdentity)
	first := testCompletePublicationInput(t, "job_first", "img_first", firstIdentity, "first")
	first.Aliases = []catalog.AliasAssignment{
		{Name: firstIdentity.VersionAlias(), Type: catalog.AliasVersion, MovementID: "move_first_version"},
	}
	_, err := store.CompletePublication(ctx, first)
	require.NoError(t, err)

	secondIdentity := testIdentity("2026.04.30-2")
	createCatalogJob(t, store, "job_second", secondIdentity)
	second := testCompletePublicationInput(t, "job_second", "img_second", secondIdentity, "second")
	_, err = store.CompletePublication(ctx, second)
	require.NoError(t, err)
	assertAliasTarget(t, store, "ubuntu-base/stable", "img_second")

	createCatalogJob(t, store, "job_first_retry", firstIdentity)
	retry := testCompletePublicationInput(t, "job_first_retry", "img_first_retry", firstIdentity, "first")
	retry.Image.SimplestreamsProductKey = first.Image.SimplestreamsProductKey
	retry.Aliases = []catalog.AliasAssignment{
		{Name: firstIdentity.VersionAlias(), Type: catalog.AliasVersion, MovementID: "move_first_retry_version"},
		{Name: "ubuntu-base/stable", Type: catalog.AliasMutable, MovementID: "move_first_retry_stable"},
	}

	image, err := store.CompletePublication(ctx, retry)

	require.NoError(t, err)
	assert.Equal(t, catalog.ImageID("img_first"), image.ID)
	assertAliasTarget(t, store, "ubuntu-base/stable", "img_first")
	assertAliasMovementCount(t, store, 4)
}

func TestCompletePublicationConflicts(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T, store *Store)
	}{
		{
			name: "different content for existing identity",
			run: func(t *testing.T, store *Store) {
				identity := testIdentity("2026.04.30-1")
				createCatalogJob(t, store, "job_original", identity)
				_, err := store.CompletePublication(
					context.Background(),
					testCompletePublicationInput(t, "job_original", "img_original", identity, "original"),
				)
				require.NoError(t, err)
				createCatalogJob(t, store, "job_conflict", identity)

				_, err = store.CompletePublication(
					context.Background(),
					testCompletePublicationInput(t, "job_conflict", "img_conflict", identity, "different"),
				)
				require.Error(t, err)
				assert.ErrorIs(t, err, catalog.ErrConflict)
			},
		},
		{
			name: "different immutable image metadata for existing identity",
			run: func(t *testing.T, store *Store) {
				identity := testIdentity("2026.04.30-1")
				original := testCompletePublicationInput(t, "job_original", "img_original", identity, "original")
				createCatalogJob(t, store, "job_original", identity)
				_, err := store.CompletePublication(context.Background(), original)
				require.NoError(t, err)
				createCatalogJob(t, store, "job_conflict", identity)
				conflict := original
				conflict.JobID = "job_conflict"
				conflict.Image.Description = "changed description"

				_, err = store.CompletePublication(context.Background(), conflict)

				require.Error(t, err)
				require.ErrorIs(t, err, catalog.ErrConflict)
			},
		},
		{
			name: "different immutable artifact metadata for existing identity",
			run: func(t *testing.T, store *Store) {
				identity := testIdentity("2026.04.30-1")
				original := testCompletePublicationInput(t, "job_original", "img_original", identity, "original")
				createCatalogJob(t, store, "job_original", identity)
				_, err := store.CompletePublication(context.Background(), original)
				require.NoError(t, err)
				createCatalogJob(t, store, "job_conflict", identity)
				conflict := original
				conflict.JobID = "job_conflict"
				conflict.Artifacts[0].SimplestreamsItemName = "changed.tar.xz"

				_, err = store.CompletePublication(context.Background(), conflict)

				require.Error(t, err)
				require.ErrorIs(t, err, catalog.ErrConflict)
			},
		},
		{
			name: "tombstoned identity reuse",
			run: func(t *testing.T, store *Store) {
				identity := testIdentity("2026.04.30-1")
				createCatalogJob(t, store, "job_original", identity)
				_, err := store.CompletePublication(
					context.Background(),
					testCompletePublicationInput(t, "job_original", "img_original", identity, "original"),
				)
				require.NoError(t, err)
				_, err = store.db.ExecContext(context.Background(), `
					UPDATE image_versions
					SET tombstoned_at = ?, tombstone_reason = ?
					WHERE id = ?
				`, formatTimestamp(testTime()), "test tombstone", "img_original")
				require.NoError(t, err)
				createCatalogJob(t, store, "job_tombstone", identity)

				_, err = store.CompletePublication(
					context.Background(),
					testCompletePublicationInput(t, "job_tombstone", "img_tombstone", identity, "original"),
				)
				require.Error(t, err)
				assert.ErrorIs(t, err, catalog.ErrConflict)
			},
		},
		{
			name: "version alias movement",
			run: func(t *testing.T, store *Store) {
				firstIdentity := testIdentity("2026.04.30-1")
				createCatalogJob(t, store, "job_first", firstIdentity)
				_, err := store.CompletePublication(
					context.Background(),
					testCompletePublicationInput(t, "job_first", "img_first", firstIdentity, "first"),
				)
				require.NoError(t, err)

				secondIdentity := testIdentity("2026.04.30-2")
				createCatalogJob(t, store, "job_second", secondIdentity)
				input := testCompletePublicationInput(t, "job_second", "img_second", secondIdentity, "second")
				input.Aliases = []catalog.AliasAssignment{
					{
						Name:       secondIdentity.VersionAlias(),
						Type:       catalog.AliasVersion,
						MovementID: "move_second_version",
					},
					{Name: "ubuntu-base/2026.04.30-1", Type: catalog.AliasVersion, MovementID: "move_conflict"},
				}

				_, err = store.CompletePublication(context.Background(), input)
				require.Error(t, err)
				assert.ErrorIs(t, err, catalog.ErrConflict)
			},
		},
		{
			name: "alias type mismatch",
			run: func(t *testing.T, store *Store) {
				firstIdentity := testIdentity("2026.04.30-1")
				createCatalogJob(t, store, "job_first", firstIdentity)
				first := testCompletePublicationInput(t, "job_first", "img_first", firstIdentity, "first")
				first.Aliases = []catalog.AliasAssignment{
					{
						Name:       firstIdentity.VersionAlias(),
						Type:       catalog.AliasVersion,
						MovementID: "move_first_version",
					},
					{Name: "ubuntu-base/stable", Type: catalog.AliasMutable, MovementID: "move_first_stable"},
				}
				_, err := store.CompletePublication(context.Background(), first)
				require.NoError(t, err)

				secondIdentity := testIdentity("2026.04.30-2")
				createCatalogJob(t, store, "job_second", secondIdentity)
				second := testCompletePublicationInput(t, "job_second", "img_second", secondIdentity, "second")
				second.Aliases = []catalog.AliasAssignment{
					{
						Name:       secondIdentity.VersionAlias(),
						Type:       catalog.AliasVersion,
						MovementID: "move_second_version",
					},
					{Name: "ubuntu-base/stable", Type: catalog.AliasVersion, MovementID: "move_second_stable"},
				}

				_, err = store.CompletePublication(context.Background(), second)
				require.Error(t, err)
				assert.ErrorIs(t, err, catalog.ErrConflict)
			},
		},
		{
			name: "inconsistent existing blob metadata",
			run: func(t *testing.T, store *Store) {
				identity := testIdentity("2026.04.30-1")
				input := testCompletePublicationInput(t, "job_blob", "img_blob", identity, "blob")
				createCatalogJob(t, store, "job_blob", identity)
				_, err := store.db.ExecContext(context.Background(), `
					INSERT INTO cas_blobs (algorithm, digest, size_bytes, cas_path, created_at)
					VALUES ('sha256', ?, 999, ?, ?)
				`,
					input.Artifacts[0].BlobDigest.String(),
					input.Artifacts[0].CASPath,
					formatTimestamp(testTime()),
				)
				require.NoError(t, err)

				_, err = store.CompletePublication(context.Background(), input)
				require.Error(t, err)
				assert.ErrorIs(t, err, catalog.ErrConflict)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.run(t, openTestStore(t))
		})
	}
}

func TestListPublishedProjectionImagesExcludesTombstonedImages(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	publishedIdentity := testIdentity("2026.04.30-1")
	createCatalogJob(t, store, "job_published", publishedIdentity)
	_, err := store.CompletePublication(
		ctx,
		testCompletePublicationInput(t, "job_published", "img_published", publishedIdentity, "published"),
	)
	require.NoError(t, err)

	tombstonedIdentity := testIdentity("2026.04.30-2")
	createCatalogJob(t, store, "job_tombstoned", tombstonedIdentity)
	tombstonedInput := testCompletePublicationInput(
		t,
		"job_tombstoned",
		"img_tombstoned",
		tombstonedIdentity,
		"tombstoned",
	)
	tombstonedInput.Aliases = []catalog.AliasAssignment{
		{
			Name:       tombstonedIdentity.Name + "/" + tombstonedIdentity.Version,
			Type:       catalog.AliasVersion,
			MovementID: "move_img_tombstoned_version",
		},
	}
	_, err = store.CompletePublication(
		ctx,
		tombstonedInput,
	)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `
		UPDATE image_versions
		SET tombstoned_at = ?, tombstone_reason = ?
		WHERE id = ?
	`, formatTimestamp(testTime()), "hidden", "img_tombstoned")
	require.NoError(t, err)

	projections, err := store.ListPublishedProjectionImages(ctx)

	require.NoError(t, err)
	require.Len(t, projections, 1)
	assert.Equal(t, catalog.ImageID("img_published"), projections[0].Image.ID)
	assert.Len(t, projections[0].Artifacts, 2)
	assert.Len(t, projections[0].Aliases, 2)
}

func testCompletePublicationInput(
	t *testing.T,
	jobID catalog.JobID,
	imageID catalog.ImageID,
	identity catalog.Identity,
	suffix string,
) catalog.CompletePublicationInput {
	t.Helper()

	metadataDigest := mustCatalogDigest(t, suffix+" metadata")
	diskDigest := mustCatalogDigest(t, suffix+" disk")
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
			SimplestreamsProductKey:   "imgsrv:" + string(imageID),
			IncusFingerprint:          "fingerprint-" + suffix,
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
			{
				Name:       identity.VersionAlias(),
				Type:       catalog.AliasVersion,
				MovementID: "move_" + string(imageID) + "_version",
			},
			{
				Name:       identity.Name + "/stable",
				Type:       catalog.AliasMutable,
				MovementID: "move_" + string(imageID) + "_stable",
			},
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

func assertAliasMovementCount(t *testing.T, store *Store, want int) {
	t.Helper()

	var got int
	require.NoError(t, store.db.QueryRowContext(
		context.Background(),
		`SELECT COUNT(*) FROM alias_movements`,
	).Scan(&got))
	assert.Equal(t, want, got)
}

func assertAliasTarget(t *testing.T, store *Store, alias string, want catalog.ImageID) {
	t.Helper()

	var got string
	require.NoError(t, store.db.QueryRowContext(
		context.Background(),
		`SELECT image_version_id FROM aliases WHERE alias = ?`,
		alias,
	).Scan(&got))
	assert.Equal(t, want, catalog.ImageID(got))
}
