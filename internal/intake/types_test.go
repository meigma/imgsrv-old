package intake

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/storage"
)

func TestUploadSessionValidateRejectsInvalidValues(t *testing.T) {
	valid := testUploadSession()
	tests := []struct {
		name    string
		mutate  func(*UploadSession)
		wantErr error
	}{
		{
			name: "invalid id",
			mutate: func(session *UploadSession) {
				session.ID = "../bad"
			},
			wantErr: ErrInvalid,
		},
		{
			name: "unknown backend kind",
			mutate: func(session *UploadSession) {
				session.BackendRef.Kind = "object"
			},
			wantErr: ErrInvalid,
		},
		{
			name: "unknown state",
			mutate: func(session *UploadSession) {
				session.State = "lost"
			},
			wantErr: ErrInvalid,
		},
		{
			name: "missing intent",
			mutate: func(session *UploadSession) {
				session.Intent = PublicationIntent{}
			},
			wantErr: ErrInvalid,
		},
		{
			name: "missing expiry",
			mutate: func(session *UploadSession) {
				session.ExpiresAt = time.Time{}
			},
			wantErr: ErrInvalid,
		},
		{
			name: "claimed without job id",
			mutate: func(session *UploadSession) {
				session.State = UploadSessionClaimed
			},
			wantErr: ErrInvalid,
		},
		{
			name: "unclaimed with job id",
			mutate: func(session *UploadSession) {
				session.JobID = "job_test"
			},
			wantErr: ErrInvalid,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := valid
			test.mutate(&session)

			err := session.Validate()

			require.Error(t, err)
			require.ErrorIs(t, err, test.wantErr)
		})
	}
}

func TestClaimUploadSessionWithJobAndSourceInputValidateRejectsMismatchedFormat(t *testing.T) {
	input := ClaimUploadSessionWithJobAndSourceInput{
		SessionID: "upl_test",
		Job: catalog.CreatePublicationJobInput{
			ID:                  "job_test",
			Identity:            testIdentity(),
			Format:              catalog.ImageFormatQCOW2,
			PublishMetadataJSON: `{"release":"ubuntu-base"}`,
			CreatedAt:           testTime(),
		},
		Source: catalog.AcceptedSourceArtifact{
			Format:         catalog.ImageFormat("raw"),
			SourceFilename: "disk.raw",
			Location: catalog.SourceLocation{
				Kind:  catalog.SourceLocationPendingImage,
				Value: "ingress/jobs/job_test/source.qcow2",
			},
			SourceSHA256: testDigest(t, "raw"),
			SizeBytes:    1,
		},
		ClaimedAt: testTime(),
	}

	err := input.Validate()

	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrInvalid)
}

func testUploadSession() UploadSession {
	return UploadSession{
		ID:         "upl_test",
		BackendRef: testBackendRef("upl_test"),
		State:      UploadSessionUploading,
		Intent:     testIntent(),
		ExpiresAt:  testTime().Add(time.Hour),
	}
}

func testClaimingSession(id UploadSessionID) UploadSession {
	session := testUploadSession()
	session.ID = id
	session.BackendRef = testBackendRef(id)
	session.State = UploadSessionClaiming

	return session
}

func testBackendRef(id UploadSessionID) UploadBackendRef {
	return UploadBackendRef{
		Kind: UploadBackendMultipart,
		ID:   string(id),
	}
}

func testIntent() PublicationIntent {
	return PublicationIntent{
		Identity:            testIdentity(),
		Format:              catalog.ImageFormatQCOW2,
		PublishMetadataJSON: `{"release":"ubuntu-base"}`,
	}
}

func testIdentity() catalog.VariantIdentity {
	return catalog.VariantIdentity{
		ReleaseName:  "ubuntu-base",
		Version:      "2026.04.30-1",
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	}
}

func testTime() time.Time {
	return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
}

func testDigest(t *testing.T, content string) storage.Digest {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	digest, err := storage.ParseSHA256Digest(hex.EncodeToString(sum[:]))
	require.NoError(t, err)

	return digest
}
