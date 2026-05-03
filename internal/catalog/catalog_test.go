package catalog

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/storage"
)

func TestJobStateValidate(t *testing.T) {
	require.NoError(t, JobRunning.Validate())

	err := JobState("publishing").Validate()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestJobKindValidate(t *testing.T) {
	require.NoError(t, JobKindPublication.Validate())

	err := JobKind("scan").Validate()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestJobPhaseValidate(t *testing.T) {
	require.NoError(t, JobPhasePublishing.Validate())

	err := JobPhase("queued").Validate()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestSetJobStateInputValidateRejectsTerminalStates(t *testing.T) {
	tests := []JobState{JobSucceeded, JobFailed}

	for _, state := range tests {
		t.Run(string(state), func(t *testing.T) {
			err := SetJobStateInput{
				ID:              "job_01",
				State:           state,
				Phase:           JobPhasePublished,
				ProgressPercent: 100,
				UpdatedAt:       time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
			}.Validate()

			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestPublicationActiveKeyPreservesFieldBoundaries(t *testing.T) {
	first := VariantIdentity{
		ReleaseName:  "a/b",
		Version:      "c",
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	}
	second := VariantIdentity{
		ReleaseName:  "a",
		Version:      "b/c",
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	}

	assert.NotEqual(
		t,
		PublicationActiveKey(first, ImageFormatQCOW2),
		PublicationActiveKey(second, ImageFormatQCOW2),
	)
}

func TestCreatePublicationJobWithSourceInputValidateRejectsMismatchedFormat(t *testing.T) {
	digest, err := storage.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)

	err = CreatePublicationJobWithSourceInput{
		Job: CreatePublicationJobInput{
			ID: "job_01",
			Identity: VariantIdentity{
				ReleaseName:  "ubuntu",
				Version:      "1",
				OS:           "ubuntu",
				Architecture: "x86_64",
				Variant:      "default",
			},
			Format:              ImageFormatQCOW2,
			PublishMetadataJSON: `{"release_name":"ubuntu","version":"1","os":"ubuntu","architecture":"x86_64","variant":"default"}`,
			CreatedAt:           time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
		},
		Source: AcceptedSourceArtifact{
			Format:         ImageFormat("raw"),
			SourceFilename: "disk.raw",
			Location:       SourceLocation{Kind: SourceLocationPendingImage, Value: "ingress/jobs/job_01/source.qcow2"},
			SourceSHA256:   digest,
			SizeBytes:      123,
		},
	}.Validate()

	require.Error(t, err)
	require.ErrorIs(t, err, ErrInvalid)
	assert.Contains(t, err.Error(), "source format must match")
}

func TestImageFormatValidate(t *testing.T) {
	require.NoError(t, ImageFormatQCOW2.Validate())

	err := ImageFormat("iso").Validate()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestSourceLocationValidate(t *testing.T) {
	require.NoError(t, SourceLocation{
		Kind:  SourceLocationPendingImage,
		Value: "ingress/jobs/job_01/source.qcow2",
	}.Validate())

	tests := []struct {
		name     string
		location SourceLocation
	}{
		{name: "empty kind", location: SourceLocation{Value: "/tmp/source.qcow2"}},
		{name: "unknown kind", location: SourceLocation{Kind: "object", Value: "bucket/key"}},
		{name: "empty value", location: SourceLocation{Kind: SourceLocationPendingImage}},
		{name: "blank value", location: SourceLocation{Kind: SourceLocationPendingImage, Value: "  "}},
		{
			name:     "invalid pending ref",
			location: SourceLocation{Kind: SourceLocationPendingImage, Value: "/tmp/source.qcow2"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.location.Validate()

			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestAcceptedSourceArtifactValidate(t *testing.T) {
	digest, err := storage.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)
	valid := AcceptedSourceArtifact{
		Format:         ImageFormatQCOW2,
		SourceFilename: "disk.qcow2",
		Location: SourceLocation{
			Kind:  SourceLocationPendingImage,
			Value: "ingress/jobs/job_01/source.qcow2",
		},
		SourceSHA256: digest,
		SizeBytes:    123,
	}

	require.NoError(t, valid.Validate())

	tests := []struct {
		name   string
		mutate func(*AcceptedSourceArtifact)
	}{
		{name: "invalid format", mutate: func(source *AcceptedSourceArtifact) { source.Format = "iso" }},
		{name: "empty filename", mutate: func(source *AcceptedSourceArtifact) { source.SourceFilename = "" }},
		{name: "empty location", mutate: func(source *AcceptedSourceArtifact) { source.Location.Value = "" }},
		{name: "invalid digest", mutate: func(source *AcceptedSourceArtifact) { source.SourceSHA256 = "invalid" }},
		{name: "negative size", mutate: func(source *AcceptedSourceArtifact) { source.SizeBytes = -1 }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := valid
			test.mutate(&source)

			err := source.Validate()

			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestAliasTypeValidate(t *testing.T) {
	require.NoError(t, AliasMutable.Validate())

	err := AliasType("channel").Validate()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestCASPathForDigest(t *testing.T) {
	digest, err := storage.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)

	path, err := CASPathForDigest(digest)

	require.NoError(t, err)
	assert.Equal(t, "cas/sha256/aa/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", path)
}

func TestImageVariantFormatValidateRejectsMismatchedCASPath(t *testing.T) {
	digest, err := storage.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)

	err = ImageVariantFormat{
		ID:             "fmt_01",
		ImageVariantID: "img_01",
		Format:         ImageFormatQCOW2,
		BlobDigest:     digest,
		SourceSHA256:   digest,
		SourceFilename: "disk.qcow2",
		SizeBytes:      123,
		CASPath:        "cas/sha256/bb/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}.Validate()

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestIncusMaterializationValidateRejectsMismatchedMetadataCASPath(t *testing.T) {
	digest, err := storage.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)

	err = IncusMaterialization{
		ID:                        "incus_01",
		ImageFormatID:             "fmt_01",
		MetadataBlobDigest:        digest,
		MetadataSourceSHA256:      digest,
		MetadataSizeBytes:         123,
		MetadataCASPath:           "cas/sha256/bb/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		SimplestreamsArchitecture: "amd64",
		SimplestreamsSerial:       "20260501_1",
		SimplestreamsProductKey:   "imgsrv:ubuntu:1:amd64:default",
		IncusFingerprint:          "fingerprint",
	}.Validate()

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestCompletePublicationInputValidateAllowsDirectOnlyFormat(t *testing.T) {
	input := testCompletePublicationInput(t)
	input.IncusMaterialization = nil

	require.NoError(t, input.Validate())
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

	metadataDigest, err := storage.ParseSHA256Digest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	require.NoError(t, err)
	rootDigest, err := storage.ParseSHA256Digest("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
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
			ID:               "img_01",
			ReleaseVersionID: "rv_ubuntu_1",
			Identity:         identity,
		},
		Format: ImageVariantFormat{
			ID:             "fmt_01",
			ImageVariantID: "img_01",
			Format:         ImageFormatQCOW2,
			BlobDigest:     rootDigest,
			SourceSHA256:   rootDigest,
			SourceFilename: "disk.qcow2",
			SizeBytes:      456,
			CASPath:        rootPath,
		},
		IncusMaterialization: &IncusMaterialization{
			ID:                        "incus_01",
			ImageFormatID:             "fmt_01",
			MetadataBlobDigest:        metadataDigest,
			MetadataSourceSHA256:      metadataDigest,
			MetadataSizeBytes:         123,
			MetadataCASPath:           metadataPath,
			SimplestreamsArchitecture: "amd64",
			SimplestreamsSerial:       "20260501_1",
			SimplestreamsProductKey:   "imgsrv:ubuntu:1:amd64:default",
			IncusFingerprint:          "fingerprint",
		},
		Aliases: []AliasAssignment{
			{Name: identity.VersionAlias(), Type: AliasVersion, MovementID: "move_version"},
		},
		CompletedAt: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
	}
}
