package intake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

func TestNewProcessingRealmValidatesLocalDirs(t *testing.T) {
	root := t.TempDir()
	uploadDir := filepath.Join(root, "uploads")
	workingDir := filepath.Join(root, "working")
	require.NoError(t, os.MkdirAll(uploadDir, 0o700))
	require.NoError(t, os.MkdirAll(workingDir, 0o700))

	realm, err := NewProcessingRealm(uploadDir, workingDir)

	require.NoError(t, err)
	assert.Equal(t, LocalUploadPath(uploadDir), realm.UploadDir)
	assert.Equal(t, LocalWorkingPath(workingDir), realm.WorkingDir)
}

func TestNewProcessingRealmRejectsInvalidDirs(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "existing")
	require.NoError(t, os.MkdirAll(existing, 0o700))

	tests := []struct {
		name       string
		uploadDir  string
		workingDir string
	}{
		{
			name:       "relative upload dir",
			uploadDir:  "uploads",
			workingDir: existing,
		},
		{
			name:       "missing working dir",
			uploadDir:  existing,
			workingDir: filepath.Join(root, "missing"),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewProcessingRealm(test.uploadDir, test.workingDir)

			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestLocalSourceClaimerClaimsCompletedUpload(t *testing.T) {
	realm := newTestRealm(t)
	uploadPath := writeCompletedUpload(t, realm, "upl_claim", "qcow2 bytes")
	claimer := NewLocalSourceClaimer(realm)

	source, err := claimer.Claim(context.Background(), ClaimSourceInput{
		Session: testClaimingSession("upl_claim"),
		Completed: CompletedUpload{
			SessionID:      "upl_claim",
			BackendRef:     testBackendRef("upl_claim"),
			LocalPath:      LocalUploadPath(uploadPath),
			SourceFilename: "../disk.qcow2",
			SizeBytes:      int64(len("qcow2 bytes")),
		},
		JobID: "job_claim",
	})

	require.NoError(t, err)
	assert.Equal(
		t,
		LocalWorkingPath(filepath.Join(string(realm.WorkingDir), "jobs", "job_claim", "disk.qcow2")),
		source.Path,
	)
	assert.Equal(t, "disk.qcow2", source.Filename)
	assert.Equal(t, catalog.ImageFormatQCOW2, source.Format)
	assert.Equal(t, testDigest(t, "qcow2 bytes"), source.Digest)
	assert.Equal(t, int64(len("qcow2 bytes")), source.SizeBytes)
	assert.FileExists(t, uploadPath)
	workingBytes, err := os.ReadFile(string(source.Path))
	require.NoError(t, err)
	assert.Equal(t, "qcow2 bytes", string(workingBytes))
}

func TestLocalSourceClaimerReusesMatchingWorkingSource(t *testing.T) {
	realm := newTestRealm(t)
	uploadPath := writeCompletedUpload(t, realm, "upl_retry", "qcow2 bytes")
	existingPath := filepath.Join(string(realm.WorkingDir), "jobs", "job_retry", "disk.qcow2")
	require.NoError(t, os.MkdirAll(filepath.Dir(existingPath), 0o700))
	require.NoError(t, os.WriteFile(existingPath, []byte("qcow2 bytes"), 0o600))
	claimer := NewLocalSourceClaimer(realm)

	source, err := claimer.Claim(context.Background(), ClaimSourceInput{
		Session: testClaimingSession("upl_retry"),
		Completed: CompletedUpload{
			SessionID:      "upl_retry",
			BackendRef:     testBackendRef("upl_retry"),
			LocalPath:      LocalUploadPath(uploadPath),
			SourceFilename: "disk.qcow2",
			SizeBytes:      int64(len("qcow2 bytes")),
		},
		JobID: "job_retry",
	})

	require.NoError(t, err)
	assert.Equal(t, LocalWorkingPath(existingPath), source.Path)
	assert.FileExists(t, uploadPath)
}

func TestLocalSourceClaimerRejectsUnsafeSources(t *testing.T) {
	realm := newTestRealm(t)
	outside := filepath.Join(t.TempDir(), "disk.qcow2")
	require.NoError(t, os.WriteFile(outside, []byte("qcow2 bytes"), 0o600))
	symlinkPath := filepath.Join(string(realm.UploadDir), "link.qcow2")
	require.NoError(t, os.Symlink(outside, symlinkPath))

	tests := []struct {
		name      string
		localPath string
		sizeBytes int64
	}{
		{
			name:      "outside upload dir",
			localPath: outside,
			sizeBytes: int64(len("qcow2 bytes")),
		},
		{
			name:      "symlink",
			localPath: symlinkPath,
			sizeBytes: int64(len("qcow2 bytes")),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			claimer := NewLocalSourceClaimer(realm)

			_, err := claimer.Claim(context.Background(), ClaimSourceInput{
				Session: testClaimingSession("upl_reject"),
				Completed: CompletedUpload{
					SessionID:      "upl_reject",
					BackendRef:     testBackendRef("upl_reject"),
					LocalPath:      LocalUploadPath(test.localPath),
					SourceFilename: "disk.qcow2",
					SizeBytes:      test.sizeBytes,
				},
				JobID: "job_reject",
			})

			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestLocalSourceClaimerDoesNotRemoveExistingWorkingSourceOnFailure(t *testing.T) {
	realm := newTestRealm(t)
	uploadPath := writeCompletedUpload(t, realm, "upl_existing", "qcow2 bytes")
	existingPath := filepath.Join(string(realm.WorkingDir), "jobs", "job_existing", "disk.qcow2")
	require.NoError(t, os.MkdirAll(filepath.Dir(existingPath), 0o700))
	require.NoError(t, os.WriteFile(existingPath, []byte("existing"), 0o600))
	claimer := NewLocalSourceClaimer(realm)

	_, err := claimer.Claim(context.Background(), ClaimSourceInput{
		Session: testClaimingSession("upl_existing"),
		Completed: CompletedUpload{
			SessionID:      "upl_existing",
			BackendRef:     testBackendRef("upl_existing"),
			LocalPath:      LocalUploadPath(uploadPath),
			SourceFilename: "disk.qcow2",
			SizeBytes:      int64(len("qcow2 bytes")),
		},
		JobID: "job_existing",
	})

	require.Error(t, err)
	require.ErrorIs(t, err, ErrConflict)
	existingBytes, readErr := os.ReadFile(existingPath)
	require.NoError(t, readErr)
	assert.Equal(t, "existing", string(existingBytes))
}

func newTestRealm(t *testing.T) ProcessingRealm {
	t.Helper()

	root := t.TempDir()
	uploadDir := filepath.Join(root, "uploads")
	workingDir := filepath.Join(root, "working")
	require.NoError(t, os.MkdirAll(uploadDir, 0o700))
	require.NoError(t, os.MkdirAll(workingDir, 0o700))
	realm, err := NewProcessingRealm(uploadDir, workingDir)
	require.NoError(t, err)

	return realm
}

func writeCompletedUpload(t *testing.T, realm ProcessingRealm, sessionID UploadSessionID, content string) string {
	t.Helper()

	uploadDir := filepath.Join(string(realm.UploadDir), "multipart", string(sessionID))
	require.NoError(t, os.MkdirAll(uploadDir, 0o700))
	uploadPath := filepath.Join(uploadDir, "disk.qcow2")
	require.NoError(t, os.WriteFile(uploadPath, []byte(content), 0o600))

	return uploadPath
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

func testDigest(t *testing.T, content string) cas.Digest {
	t.Helper()

	sum := sha256.Sum256([]byte(content))
	digest, err := cas.ParseSHA256Digest(hex.EncodeToString(sum[:]))
	require.NoError(t, err)

	return digest
}
