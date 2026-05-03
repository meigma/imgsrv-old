//go:build integration

package integration

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

func TestUploadFlowClaimsSourceArtifact(t *testing.T) {
	tests := []struct {
		name string
		env  func(*testing.T) *environment
	}{
		{name: "sqlite", env: func(t *testing.T) *environment { return newEnvironment(t) }},
		{name: "postgres", env: newPostgresEnvironment},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			runUploadFlowClaimsSourceArtifact(t, test.env(t))
		})
	}
}

func runUploadFlowClaimsSourceArtifact(t *testing.T, env *environment) {
	t.Helper()

	client := env.client()
	sourceBytes := []byte("qcow2 integration test bytes")
	createInput := validCreateImageRequest()

	created := client.createImage(t, createInput)

	assert.Equal(t, intake.UploadSessionUploading, created.State)
	assert.Equal(t, "/api/uploads/"+created.UploadSessionID, created.Location)
	assert.Equal(t, "/api/uploads/tus/", created.TusCreationURL)
	assert.Equal(t, catalog.ImageFormatQCOW2, created.Format)
	assert.Equal(t, createInput.ReleaseName, created.Identity.ReleaseName)
	assert.Equal(t, createInput.Version, created.Identity.Version)
	assert.Equal(t, createInput.OS, created.Identity.OS)
	assert.Equal(t, createInput.Architecture, created.Identity.Architecture)
	assert.Equal(t, createInput.Variant, created.Identity.Variant)
	assert.Equal(t, created.UploadSessionID, created.TusMetadata[uploadSessionMetadata])
	assert.NotEmpty(t, created.TusUploadMetadata)

	uploadURL := client.createTusUpload(t, created, "disk.qcow2", len(sourceBytes))
	client.patchTusUpload(t, uploadURL, sourceBytes)
	status := client.waitForClaimedUpload(t, created.UploadSessionID)

	assert.Equal(t, created.UploadSessionID, status.UploadSessionID)
	assert.Equal(t, "/api/jobs/"+status.JobID, status.JobURL)

	env.stop(t)
	inspector := env.inspector(t)
	defer inspector.close(t)

	session := inspector.uploadSession(t, intake.UploadSessionID(created.UploadSessionID))
	assert.Equal(t, intake.UploadBackendTus, session.BackendRef.Kind)
	assert.Equal(t, created.UploadSessionID, session.BackendRef.ID)
	assert.Equal(t, intake.UploadSessionClaimed, session.State)
	assert.Equal(t, catalog.JobID(status.JobID), session.JobID)

	job := inspector.publicationJob(t, catalog.JobID(status.JobID))
	assert.Equal(t, catalog.JobQueued, job.State)
	assert.Equal(t, catalog.JobPhaseReceived, job.Phase)
	assert.Equal(t, createInput.ReleaseName, job.Identity.ReleaseName)
	assert.Equal(t, createInput.Version, job.Identity.Version)
	assert.Equal(t, createInput.OS, job.Identity.OS)
	assert.Equal(t, createInput.Architecture, job.Identity.Architecture)
	assert.Equal(t, createInput.Variant, job.Identity.Variant)
	assert.Equal(t, catalog.ImageFormatQCOW2, job.Format)
	require.Len(t, job.Sources, 1)

	source := job.Sources[0]
	assert.Equal(t, catalog.ImageFormatQCOW2, source.Format)
	assert.Equal(t, "disk.qcow2", source.SourceFilename)
	assert.Equal(t, int64(len(sourceBytes)), source.SizeBytes)
	assert.Equal(t, expectedSHA256(sourceBytes), source.SourceSHA256.String())
	sourcePath := inspector.assertWorkingSource(t, source, sourceBytes)
	assert.Equal(t, "disk.qcow2", filepath.Base(sourcePath))

	inspector.assertTusUploadCleaned(t, created.UploadSessionID)
	inspector.assertNoCASBlobs(t)
}

func validCreateImageRequest() createImageRequest {
	return createImageRequest{
		ReleaseName:  "ubuntu-base",
		Version:      "2026.04.30-integration",
		OS:           "ubuntu",
		Architecture: "x86_64",
		Variant:      "default",
	}
}

func expectedSHA256(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}
