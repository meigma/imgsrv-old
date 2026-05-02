package upload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
)

func TestServiceAcceptStagesUploadAndCreatesQueuedJob(t *testing.T) {
	repo := &fakeRepository{}
	service := newTestService(t, repo, Options{})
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
	require.Equal(t, 1, repo.calls)
	assert.Equal(t, metadata, repo.input.Job.PublishMetadataJSON)
	assert.Equal(t, filepath.Join(service.stagingDir, "jobs", "job_test"), repo.input.Job.StagingPath)
	assert.Equal(t, filepath.Join(service.stagingDir, "jobs", "job_test", "disk.qcow2"), repo.input.Upload.StagingPath)
	assert.Equal(t, "disk.qcow2", repo.input.Upload.SourceFilename)
	assert.Equal(t, int64(len("qcow2 bytes")), repo.input.Upload.SizeBytes)
	assert.Equal(t, mustDigest(t, "qcow2 bytes"), repo.input.Upload.SourceSHA256)
	assert.Equal(t, testNow(), repo.input.Job.CreatedAt)

	staged, err := os.ReadFile(repo.input.Upload.StagingPath)
	require.NoError(t, err)
	assert.Equal(t, "qcow2 bytes", string(staged))
}

func TestServiceAcceptCleansStagingOnValidationFailureAfterFilePart(t *testing.T) {
	repo := &fakeRepository{}
	service := newTestService(t, repo, Options{})
	reader := newMultipartReader(t,
		filePart(t, "disk.qcow2", "qcow2 bytes"),
		metadataPart(t, `{"release_name":""}`),
	)

	_, err := service.Accept(context.Background(), reader)

	require.Error(t, err)
	require.ErrorIs(t, err, ErrInvalidInput)
	assert.Equal(t, 0, repo.calls)
	assert.NoDirExists(t, filepath.Join(service.stagingDir, "jobs", "job_test"))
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
	assert.Equal(t, 0, repo.calls)
	assert.NoDirExists(t, filepath.Join(service.stagingDir, "jobs", "job_test"))
}

func TestServiceAcceptCleansStagingWhenRepositoryRejectsUpload(t *testing.T) {
	repo := &fakeRepository{err: catalog.ErrActivePublication}
	service := newTestService(t, repo, Options{})
	reader := newMultipartReader(t,
		metadataPart(t, validMetadata()),
		filePart(t, "disk.qcow2", "qcow2 bytes"),
	)

	_, err := service.Accept(context.Background(), reader)

	require.Error(t, err)
	require.ErrorIs(t, err, catalog.ErrActivePublication)
	assert.Equal(t, 1, repo.calls)
	assert.NoDirExists(t, filepath.Join(service.stagingDir, "jobs", "job_test"))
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
	assert.Equal(t, 0, repo.calls)
	assert.NoDirExists(t, filepath.Join(service.stagingDir, "jobs", "job_test"))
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
			assert.Equal(t, 0, repo.calls)
		})
	}
}

func newTestService(t *testing.T, repo Repository, options Options) *Service {
	t.Helper()

	options.Repository = repo
	options.StagingDir = t.TempDir()
	options.NewJobID = func() (catalog.JobID, error) {
		return "job_test", nil
	}
	options.Now = testNow
	service, err := NewService(options)
	require.NoError(t, err)

	return service
}

type fakeRepository struct {
	input catalog.CreatePublicationJobWithUploadInput
	err   error
	calls int
}

func (repo *fakeRepository) CreatePublicationJobWithUpload(
	_ context.Context,
	input catalog.CreatePublicationJobWithUploadInput,
) (catalog.PublicationJob, error) {
	repo.calls++
	repo.input = input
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
			StagingPath:     input.Job.StagingPath,
			CreatedAt:       input.Job.CreatedAt,
			UpdatedAt:       input.Job.CreatedAt,
		},
		Identity:            input.Job.Identity,
		Format:              input.Job.Format,
		PublishMetadataJSON: input.Job.PublishMetadataJSON,
		Uploads:             []catalog.PublicationJobUpload{input.Upload},
	}, nil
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
