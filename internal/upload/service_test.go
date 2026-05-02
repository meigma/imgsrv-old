package upload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

func TestServiceAcceptStagesUploadAndCreatesQueuedJob(t *testing.T) {
	repo := &fakeRepository{}
	service := newTestService(t, repo, Options{})
	sourcePath := filepath.Join(string(service.realm.WorkingDir), "jobs", "job_test", "disk.qcow2")
	metadata := `{"release_name":"ubuntu-base","version":"2026.04.30-1","os":"ubuntu","architecture":"x86_64","variant":"default","description":"kept raw"}`
	reader := newMultipartReader(t,
		metadataPart(t, metadata),
		filePart(t, "../disk.qcow2", "qcow2 bytes"),
	)

	accepted, err := service.Accept(context.Background(), reader)

	require.NoError(t, err)
	assert.Equal(t, catalog.JobID("job_test"), accepted.Job.ID)
	assert.Equal(t, catalog.JobQueued, accepted.Job.State)
	assert.Equal(t, catalog.JobPhaseReceived, accepted.Job.Phase)
	require.Equal(t, 1, repo.claimCalls)
	assert.Equal(t, metadata, repo.claimInput.Job.PublishMetadataJSON)
	assert.Equal(t, intake.UploadBackendMultipart, repo.createInput.BackendRef.Kind)
	assert.Equal(t, "upl_test", repo.createInput.BackendRef.ID)
	assert.Equal(t, testNow().Add(defaultSessionTTL), repo.createInput.ExpiresAt)
	assert.Equal(t, catalog.SourceLocationLocalPath, repo.claimInput.Source.Location.Kind)
	assert.Equal(t, sourcePath, repo.claimInput.Source.Location.Value)
	assert.True(t, filepath.IsAbs(repo.claimInput.Source.Location.Value))
	assert.Equal(t, "disk.qcow2", repo.claimInput.Source.SourceFilename)
	assert.Equal(t, int64(len("qcow2 bytes")), repo.claimInput.Source.SizeBytes)
	assert.Equal(t, mustDigest(t, "qcow2 bytes"), repo.claimInput.Source.SourceSHA256)
	assert.Equal(t, repo.claimInput.Source, accepted.Source)
	assert.Equal(t, testNow(), repo.claimInput.Job.CreatedAt)

	staged, err := os.ReadFile(repo.claimInput.Source.Location.Value)
	require.NoError(t, err)
	assert.Equal(t, "qcow2 bytes", string(staged))
	assert.NoDirExists(t, filepath.Join(string(service.realm.UploadDir), "multipart", "upl_test"))
}

func TestServiceAcceptCleansLocalProcessingOnValidationFailureAfterFilePart(t *testing.T) {
	repo := &fakeRepository{}
	service := newTestService(t, repo, Options{})
	reader := newMultipartReader(t,
		filePart(t, "disk.qcow2", "qcow2 bytes"),
		metadataPart(t, `{"release_name":""}`),
	)

	_, err := service.Accept(context.Background(), reader)

	require.Error(t, err)
	require.ErrorIs(t, err, ErrInvalidInput)
	assert.Equal(t, 0, repo.claimCalls)
	assert.NoDirExists(t, filepath.Join(string(service.realm.UploadDir), "multipart", "upl_test"))
	assert.NoDirExists(t, filepath.Join(string(service.realm.WorkingDir), "jobs", "job_test"))
}

func TestServiceAcceptRejectsUploadsOverConfiguredLimit(t *testing.T) {
	repo := &fakeRepository{}
	service := newTestService(t, repo, Options{MaxUploadBytes: 4})
	reader := newMultipartReader(t,
		metadataPart(t, validMetadata()),
		filePart(t, "disk.qcow2", "12345"),
	)

	_, err := service.Accept(context.Background(), reader)

	require.Error(t, err)
	require.ErrorIs(t, err, ErrTooLarge)
	assert.Equal(t, 0, repo.claimCalls)
	assert.NoDirExists(t, filepath.Join(string(service.realm.UploadDir), "multipart", "upl_test"))
	assert.NoDirExists(t, filepath.Join(string(service.realm.WorkingDir), "jobs", "job_test"))
}

func TestServiceAcceptPreservesLocalProcessingWhenDurableClaimFailsTransiently(t *testing.T) {
	repoErr := errors.New("repository unavailable")
	repo := &fakeRepository{err: repoErr}
	service := newTestService(t, repo, Options{})
	reader := newMultipartReader(t,
		metadataPart(t, validMetadata()),
		filePart(t, "disk.qcow2", "qcow2 bytes"),
	)

	_, err := service.Accept(context.Background(), reader)

	require.Error(t, err)
	require.ErrorIs(t, err, repoErr)
	assert.Equal(t, 1, repo.claimCalls)
	assert.Equal(t, 0, repo.abandonCalls)
	assert.FileExists(t, filepath.Join(string(service.realm.UploadDir), "multipart", "upl_test", "disk.qcow2"))
	assert.FileExists(t, filepath.Join(string(service.realm.WorkingDir), "jobs", "job_test", "disk.qcow2"))
}

func TestServiceAcceptAbandonsAndCleansLocalProcessingOnActivePublicationConflict(t *testing.T) {
	repo := &fakeRepository{err: catalog.ErrActivePublication}
	service := newTestService(t, repo, Options{})
	reader := newMultipartReader(t,
		metadataPart(t, validMetadata()),
		filePart(t, "disk.qcow2", "qcow2 bytes"),
	)

	_, err := service.Accept(context.Background(), reader)

	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrActivePublication)
	assert.Equal(t, 1, repo.claimCalls)
	assert.Equal(t, 1, repo.abandonCalls)
	assert.Equal(t, intake.UploadSessionID("upl_test"), repo.abandonInput.ID)
	assert.Equal(t, testNow(), repo.abandonInput.AbandonedAt)
	assert.NoDirExists(t, filepath.Join(string(service.realm.UploadDir), "multipart", "upl_test"))
	assert.NoDirExists(t, filepath.Join(string(service.realm.WorkingDir), "jobs", "job_test"))
}

func TestServiceAcceptPreservesLocalProcessingWhenActiveConflictAbandonFails(t *testing.T) {
	repo := &fakeRepository{
		err:        catalog.ErrActivePublication,
		abandonErr: errors.New("abandon unavailable"),
	}
	service := newTestService(t, repo, Options{})
	reader := newMultipartReader(t,
		metadataPart(t, validMetadata()),
		filePart(t, "disk.qcow2", "qcow2 bytes"),
	)

	_, err := service.Accept(context.Background(), reader)

	require.Error(t, err)
	require.NotErrorIs(t, err, catalog.ErrActivePublication)
	assert.Equal(t, 1, repo.claimCalls)
	assert.Equal(t, 1, repo.abandonCalls)
	assert.FileExists(t, filepath.Join(string(service.realm.UploadDir), "multipart", "upl_test", "disk.qcow2"))
	assert.FileExists(t, filepath.Join(string(service.realm.WorkingDir), "jobs", "job_test", "disk.qcow2"))
}

func TestServiceAcceptRejectsUnsupportedExtraPartsBeforeCommit(t *testing.T) {
	repo := &fakeRepository{}
	service := newTestService(t, repo, Options{})
	reader := newMultipartReader(t,
		metadataPart(t, validMetadata()),
		filePart(t, "disk.qcow2", "qcow2 bytes"),
		fieldPart(t, "extra", "nope"),
	)

	_, err := service.Accept(context.Background(), reader)

	require.Error(t, err)
	require.ErrorIs(t, err, ErrInvalidInput)
	assert.Equal(t, 0, repo.claimCalls)
	assert.NoDirExists(t, filepath.Join(string(service.realm.UploadDir), "multipart", "upl_test"))
	assert.NoDirExists(t, filepath.Join(string(service.realm.WorkingDir), "jobs", "job_test"))
}

func TestServiceAcceptRejectsMissingParts(t *testing.T) {
	tests := []struct {
		name  string
		parts []multipartPart
	}{
		{
			name:  "missing metadata",
			parts: []multipartPart{filePart(t, "disk.qcow2", "qcow2 bytes")},
		},
		{
			name:  "missing qcow2",
			parts: []multipartPart{metadataPart(t, validMetadata())},
		},
		{
			name: "empty qcow2",
			parts: []multipartPart{
				metadataPart(t, validMetadata()),
				filePart(t, "disk.qcow2", ""),
			},
		},
		{
			name: "empty filename",
			parts: []multipartPart{
				metadataPart(t, validMetadata()),
				filePart(t, "", "qcow2 bytes"),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo := &fakeRepository{}
			service := newTestService(t, repo, Options{})

			_, err := service.Accept(context.Background(), newMultipartReader(t, test.parts...))

			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidInput)
			assert.Equal(t, 0, repo.claimCalls)
		})
	}
}

func newTestService(t *testing.T, repo Repository, options Options) *Service {
	t.Helper()

	options.Repository = repo
	root := t.TempDir()
	options.UploadDir = filepath.Join(root, "uploads")
	options.WorkingDir = filepath.Join(root, "working")
	require.NoError(t, os.MkdirAll(options.UploadDir, 0o700))
	require.NoError(t, os.MkdirAll(options.WorkingDir, 0o700))
	options.NewJobID = func() (catalog.JobID, error) {
		return "job_test", nil
	}
	options.NewUploadSessionID = func() (intake.UploadSessionID, error) {
		return "upl_test", nil
	}
	options.Now = testNow
	service, err := NewService(options)
	require.NoError(t, err)

	return service
}

type fakeRepository struct {
	createInput  intake.CreateUploadSessionInput
	claimInput   intake.ClaimUploadSessionWithJobAndSourceInput
	abandonInput intake.AbandonUploadSessionInput
	err          error
	abandonErr   error
	claimCalls   int
	abandonCalls int
}

func (repo *fakeRepository) CreateUploadSession(
	_ context.Context,
	input intake.CreateUploadSessionInput,
) (intake.UploadSession, error) {
	repo.createInput = input

	return intake.UploadSession{
		ID:         input.ID,
		BackendRef: input.BackendRef,
		State:      intake.UploadSessionUploading,
		Intent:     input.Intent,
		ExpiresAt:  input.ExpiresAt,
	}, nil
}

func (repo *fakeRepository) MarkUploadSessionFinished(
	_ context.Context,
	input intake.MarkUploadSessionFinishedInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{
		ID:         input.ID,
		BackendRef: repo.createInput.BackendRef,
		State:      intake.UploadSessionFinishedUnclaimed,
		Intent:     repo.createInput.Intent,
		ExpiresAt:  repo.createInput.ExpiresAt,
	}, nil
}

func (repo *fakeRepository) BeginUploadSessionClaim(
	_ context.Context,
	input intake.BeginUploadSessionClaimInput,
) (intake.UploadSession, error) {
	return intake.UploadSession{
		ID:         input.ID,
		BackendRef: repo.createInput.BackendRef,
		State:      intake.UploadSessionClaiming,
		Intent:     repo.createInput.Intent,
		ExpiresAt:  repo.createInput.ExpiresAt,
	}, nil
}

func (repo *fakeRepository) ClaimUploadSessionWithJobAndSource(
	_ context.Context,
	input intake.ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	repo.claimCalls++
	repo.claimInput = input
	if repo.err != nil {
		return catalog.PublicationJob{}, repo.err
	}

	return catalog.PublicationJob{
		Job: catalog.Job{
			ID:              input.Job.ID,
			Kind:            catalog.JobKindPublication,
			State:           catalog.JobQueued,
			Phase:           catalog.JobPhaseReceived,
			ProgressPercent: 0,
			ActiveKey:       input.Job.ActiveKey(),
			CreatedAt:       input.Job.CreatedAt,
			UpdatedAt:       input.Job.CreatedAt,
		},
		Identity:            input.Job.Identity,
		Format:              input.Job.Format,
		PublishMetadataJSON: input.Job.PublishMetadataJSON,
		Sources:             []catalog.AcceptedSourceArtifact{input.Source},
	}, nil
}

func (repo *fakeRepository) AbandonUploadSession(
	_ context.Context,
	input intake.AbandonUploadSessionInput,
) (intake.UploadSession, error) {
	repo.abandonCalls++
	repo.abandonInput = input
	if repo.abandonErr != nil {
		return intake.UploadSession{}, repo.abandonErr
	}

	return intake.UploadSession{
		ID:         input.ID,
		BackendRef: repo.createInput.BackendRef,
		State:      intake.UploadSessionAbandoned,
		Intent:     repo.createInput.Intent,
		ExpiresAt:  repo.createInput.ExpiresAt,
	}, nil
}

func (repo *fakeRepository) ListReconcilableUploadSessions(
	context.Context,
	time.Time,
) ([]intake.UploadSession, error) {
	return nil, nil
}

type multipartPart func(*testing.T, *multipart.Writer)

func newMultipartReader(t *testing.T, parts ...multipartPart) *multipart.Reader {
	t.Helper()

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	for _, part := range parts {
		part(t, writer)
	}
	require.NoError(t, writer.Close())
	_, params, err := mime.ParseMediaType(writer.FormDataContentType())
	require.NoError(t, err)

	return multipart.NewReader(bytes.NewReader(body.Bytes()), params["boundary"])
}

func metadataPart(t *testing.T, value string) multipartPart {
	t.Helper()

	return fieldPart(t, "metadata", value)
}

func fieldPart(_ *testing.T, name string, value string) multipartPart {
	return func(t *testing.T, writer *multipart.Writer) {
		t.Helper()

		part, err := writer.CreateFormField(name)
		require.NoError(t, err)
		_, err = io.WriteString(part, value)
		require.NoError(t, err)
	}
}

func filePart(_ *testing.T, filename string, value string) multipartPart {
	return func(t *testing.T, writer *multipart.Writer) {
		t.Helper()

		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{
			"name":     "qcow2",
			"filename": filename,
		}))
		header.Set("Content-Type", "application/octet-stream")
		part, err := writer.CreatePart(header)
		require.NoError(t, err)
		_, err = io.WriteString(part, value)
		require.NoError(t, err)
	}
}

func validMetadata() string {
	return `{"release_name":"ubuntu-base","version":"2026.04.30-1","os":"ubuntu","architecture":"x86_64","variant":"default"}`
}

func testNow() time.Time {
	return time.Date(2026, 5, 1, 21, 0, 0, 0, time.UTC)
}

func mustDigest(t *testing.T, content string) cas.Digest {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	digest, err := cas.ParseSHA256Digest(hex.EncodeToString(sum[:]))
	require.NoError(t, err)

	return digest
}

var _ Repository = (*fakeRepository)(nil)
