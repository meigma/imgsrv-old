package catalog

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/cas"
)

func TestJobStateValidate(t *testing.T) {
	require.NoError(t, JobPublishing.Validate())

	err := JobState("queued").Validate()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestSetPublicationJobStateInputValidateRejectsTerminalStates(t *testing.T) {
	tests := []JobState{JobPublished, JobFailed}

	for _, state := range tests {
		t.Run(string(state), func(t *testing.T) {
			err := SetPublicationJobStateInput{
				ID:              "job_01",
				State:           state,
				ProgressPercent: 100,
				UpdatedAt:       time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
			}.Validate()

			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestArtifactTypeValidate(t *testing.T) {
	require.NoError(t, ArtifactRootDisk.Validate())

	err := ArtifactType("manifest").Validate()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestAliasTypeValidate(t *testing.T) {
	require.NoError(t, AliasMutable.Validate())

	err := AliasType("channel").Validate()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestCASPathForDigest(t *testing.T) {
	digest, err := cas.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)

	path, err := CASPathForDigest(digest)

	require.NoError(t, err)
	assert.Equal(t, "cas/sha256/aa/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", path)
}

func TestImageArtifactValidateRejectsMismatchedCASPath(t *testing.T) {
	digest, err := cas.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)

	err = ImageArtifact{
		Type:                  ArtifactIncusMetadata,
		BlobDigest:            digest,
		SourceSHA256:          digest,
		SizeBytes:             123,
		CASPath:               "cas/sha256/bb/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		SimplestreamsItemName: "incus.tar.xz",
		SimplestreamsFType:    "incus.tar.xz",
	}.Validate()

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestCompletePublicationInputValidateRequiresSplitVMArtifactSet(t *testing.T) {
	digest, err := cas.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)
	casPath, err := CASPathForDigest(digest)
	require.NoError(t, err)

	input := CompletePublicationInput{
		JobID:          "job_01",
		Release:        Release{ID: "rel_ubuntu", Name: "ubuntu"},
		ReleaseVersion: ReleaseVersion{ID: "rv_ubuntu_1", ReleaseID: "rel_ubuntu", Version: "1"},
		Variant: ImageVariant{
			ID:               "img_01",
			ReleaseVersionID: "rv_ubuntu_1",
			Identity: VariantIdentity{
				ReleaseName:  "ubuntu",
				Version:      "1",
				OS:           "linux",
				Architecture: "x86_64",
				Variant:      "default",
			},
			SimplestreamsArchitecture: "amd64",
			ImageType:                 ImageTypeVirtualMachine,
			SimplestreamsSerial:       "20260501_1",
			SimplestreamsProductKey:   "imgsrv:ubuntu:1:amd64:default",
			IncusFingerprint:          "fingerprint",
		},
		Artifacts: []ImageArtifact{
			{
				Type:                  ArtifactIncusMetadata,
				BlobDigest:            digest,
				SourceSHA256:          digest,
				SizeBytes:             123,
				CASPath:               casPath,
				SimplestreamsItemName: "incus.tar.xz",
				SimplestreamsFType:    "incus.tar.xz",
			},
		},
		CompletedAt: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
	}

	err = input.Validate()

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestCompletePublicationInputValidateRequiresVersionAlias(t *testing.T) {
	input := testCompletePublicationInput(t)
	input.Aliases = nil

	err := input.Validate()

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func testCompletePublicationInput(t *testing.T) CompletePublicationInput {
	t.Helper()

	metadataDigest, err := cas.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)
	rootDigest, err := cas.ParseSHA256Digest("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	require.NoError(t, err)
	metadataPath, err := CASPathForDigest(metadataDigest)
	require.NoError(t, err)
	rootPath, err := CASPathForDigest(rootDigest)
	require.NoError(t, err)
	identity := VariantIdentity{
		ReleaseName:  "ubuntu",
		Version:      "1",
		OS:           "linux",
		Architecture: "x86_64",
		Variant:      "default",
	}

	return CompletePublicationInput{
		JobID:          "job_01",
		Release:        Release{ID: "rel_ubuntu", Name: "ubuntu"},
		ReleaseVersion: ReleaseVersion{ID: "rv_ubuntu_1", ReleaseID: "rel_ubuntu", Version: "1"},
		Variant: ImageVariant{
			ID:                        "img_01",
			ReleaseVersionID:          "rv_ubuntu_1",
			Identity:                  identity,
			SimplestreamsArchitecture: "amd64",
			ImageType:                 ImageTypeVirtualMachine,
			SimplestreamsSerial:       "20260501_1",
			SimplestreamsProductKey:   "imgsrv:ubuntu:1:amd64:default",
			IncusFingerprint:          "fingerprint",
		},
		Artifacts: []ImageArtifact{
			{
				Type:                  ArtifactIncusMetadata,
				BlobDigest:            metadataDigest,
				SourceSHA256:          metadataDigest,
				SizeBytes:             123,
				CASPath:               metadataPath,
				SimplestreamsItemName: "incus.tar.xz",
				SimplestreamsFType:    "incus.tar.xz",
			},
			{
				Type:                  ArtifactRootDisk,
				BlobDigest:            rootDigest,
				SourceSHA256:          rootDigest,
				SizeBytes:             456,
				CASPath:               rootPath,
				SimplestreamsItemName: "disk.qcow2",
				SimplestreamsFType:    "disk-kvm.img",
			},
		},
		Aliases: []AliasAssignment{
			{Name: identity.VersionAlias(), Type: AliasVersion, MovementID: "move_version"},
		},
		CompletedAt: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
	}
}
