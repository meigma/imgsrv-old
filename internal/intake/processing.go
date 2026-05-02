package intake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const (
	claimedDiskFilename = "disk.qcow2"
	dirMode             = 0o755
)

// LocalUploadPath is a completed upload-backend-owned local filesystem path.
type LocalUploadPath string

// LocalWorkingPath is an imgsrv/job-owned local processing path.
type LocalWorkingPath string

// ProcessingRealm defines the local filesystem boundary shared by upload and job processing.
type ProcessingRealm struct {
	// UploadDir is the local directory owned by the upload backend.
	UploadDir LocalUploadPath

	// WorkingDir is the local directory owned by imgsrv jobs.
	WorkingDir LocalWorkingPath
}

// NewProcessingRealm validates a local upload/working directory pair.
func NewProcessingRealm(uploadDir string, workingDir string) (ProcessingRealm, error) {
	uploadPath, err := validateLocalDir("upload dir", uploadDir)
	if err != nil {
		return ProcessingRealm{}, err
	}
	workingPath, err := validateLocalDir("working dir", workingDir)
	if err != nil {
		return ProcessingRealm{}, err
	}
	if same, err := sameFilesystem(uploadPath, workingPath); err != nil {
		return ProcessingRealm{}, err
	} else if !same {
		return ProcessingRealm{}, fmt.Errorf(
			"%w: upload dir and working dir must be on the same filesystem",
			ErrInvalid,
		)
	}
	if err := validateMoveSupport(uploadPath, workingPath); err != nil {
		return ProcessingRealm{}, err
	}

	return ProcessingRealm{
		UploadDir:  LocalUploadPath(uploadPath),
		WorkingDir: LocalWorkingPath(workingPath),
	}, nil
}

// CompletedUpload describes a backend-completed local upload ready to claim.
type CompletedUpload struct {
	// SessionID identifies the imgsrv upload session this upload belongs to.
	SessionID UploadSessionID

	// BackendRef identifies the backend-owned upload object.
	BackendRef UploadBackendRef

	// LocalPath is the backend-owned completed local file.
	LocalPath LocalUploadPath

	// SourceFilename is the caller-provided filename.
	SourceFilename string

	// SizeBytes is the completed upload size in bytes.
	SizeBytes int64
}

// Validate verifies that the completed upload is complete enough to claim.
func (upload CompletedUpload) Validate() error {
	if err := upload.SessionID.Validate(); err != nil {
		return err
	}
	if err := upload.BackendRef.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(string(upload.LocalPath)) == "" {
		return fmt.Errorf("%w: completed upload local path is required", ErrInvalid)
	}
	if strings.TrimSpace(upload.SourceFilename) == "" {
		return fmt.Errorf("%w: completed upload source filename is required", ErrInvalid)
	}
	if upload.SizeBytes < 0 {
		return fmt.Errorf("%w: completed upload size bytes must be non-negative", ErrInvalid)
	}

	return nil
}

// WorkingSource describes a job-owned local source file ready to become an accepted source artifact.
type WorkingSource struct {
	// Path is the job-owned local source file.
	Path LocalWorkingPath

	// Filename is the caller-provided source filename.
	Filename string

	// Format is the image format represented by the source file.
	Format catalog.ImageFormat

	// Digest is the sha256 digest of the source file.
	Digest cas.Digest

	// SizeBytes is the source file size in bytes.
	SizeBytes int64
}

// AcceptedSourceArtifact converts the working source into the catalog-facing source artifact.
func (source WorkingSource) AcceptedSourceArtifact() catalog.AcceptedSourceArtifact {
	return catalog.AcceptedSourceArtifact{
		Format:         source.Format,
		SourceFilename: source.Filename,
		Location: catalog.SourceLocation{
			Kind:  catalog.SourceLocationLocalPath,
			Value: string(source.Path),
		},
		SourceSHA256: source.Digest,
		SizeBytes:    source.SizeBytes,
	}
}

// ClaimSourceInput claims a completed upload into job-owned working storage.
type ClaimSourceInput struct {
	// Session is the durable upload session being claimed.
	Session UploadSession

	// Completed is the backend-completed local upload.
	Completed CompletedUpload

	// JobID identifies the job that will own the working source path.
	JobID catalog.JobID
}

// SourceClaimer claims completed uploads into job-owned local processing paths.
type SourceClaimer interface {
	Claim(context.Context, ClaimSourceInput) (WorkingSource, error)
}

// LocalSourceClaimer claims local uploads into the local processing realm.
type LocalSourceClaimer struct {
	realm ProcessingRealm
}

// NewLocalSourceClaimer constructs a local source claimer for a validated processing realm.
func NewLocalSourceClaimer(realm ProcessingRealm) LocalSourceClaimer {
	return LocalSourceClaimer{realm: realm}
}

// Claim links or copies a backend-owned completed upload into job-owned working storage.
func (claimer LocalSourceClaimer) Claim(ctx context.Context, input ClaimSourceInput) (WorkingSource, error) {
	if err := ctx.Err(); err != nil {
		return WorkingSource{}, err
	}
	if err := input.validate(); err != nil {
		return WorkingSource{}, err
	}

	sourcePath, err := claimer.validatedUploadPath(input.Completed)
	if err != nil {
		return WorkingSource{}, err
	}
	jobDir := filepath.Join(string(claimer.realm.WorkingDir), "jobs", string(input.JobID))
	targetPath := filepath.Join(jobDir, claimedDiskFilename)
	if mkdirErr := os.MkdirAll(jobDir, dirMode); mkdirErr != nil {
		return WorkingSource{}, fmt.Errorf("create working job directory: %w", mkdirErr)
	}

	targetCreated := false
	claimed := false
	defer func() {
		if !claimed {
			if targetCreated {
				_ = os.Remove(targetPath)
			}
			_ = os.Remove(jobDir)
		}
	}()
	if claimErr := claimLocalFile(sourcePath, targetPath); claimErr != nil {
		return WorkingSource{}, claimErr
	}
	targetCreated = true

	digest, sizeBytes, err := digestLocalFile(targetPath)
	if err != nil {
		return WorkingSource{}, err
	}
	claimed = true

	return WorkingSource{
		Path:      LocalWorkingPath(targetPath),
		Filename:  filepath.Base(filepath.ToSlash(input.Completed.SourceFilename)),
		Format:    input.Session.Intent.Format,
		Digest:    digest,
		SizeBytes: sizeBytes,
	}, nil
}

// CleanupWorkingSource removes a job-owned working source after an uncommitted claim failure.
func CleanupWorkingSource(source WorkingSource) error {
	if strings.TrimSpace(string(source.Path)) == "" {
		return nil
	}

	return os.RemoveAll(filepath.Dir(string(source.Path)))
}

func (input ClaimSourceInput) validate() error {
	if err := input.Session.Validate(); err != nil {
		return err
	}
	if input.Session.State != UploadSessionClaiming {
		return fmt.Errorf("%w: upload session %q is not claiming", ErrConflict, input.Session.ID)
	}
	if err := input.Completed.Validate(); err != nil {
		return err
	}
	if input.Completed.SessionID != input.Session.ID {
		return fmt.Errorf("%w: completed upload session id does not match", ErrInvalid)
	}
	if input.Completed.BackendRef != input.Session.BackendRef {
		return fmt.Errorf("%w: completed upload backend ref does not match", ErrInvalid)
	}
	if err := input.JobID.Validate(); err != nil {
		return err
	}

	return nil
}

func (claimer LocalSourceClaimer) validatedUploadPath(upload CompletedUpload) (string, error) {
	sourcePath, err := filepath.Abs(string(upload.LocalPath))
	if err != nil {
		return "", fmt.Errorf("resolve completed upload path: %w", err)
	}
	if !pathWithin(string(claimer.realm.UploadDir), sourcePath) {
		return "", fmt.Errorf("%w: completed upload path must be inside upload dir", ErrInvalid)
	}

	info, err := os.Lstat(sourcePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: completed upload not found", ErrNotFound)
		}

		return "", fmt.Errorf("stat completed upload: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: completed upload must be a regular file", ErrInvalid)
	}
	if info.Size() != upload.SizeBytes {
		return "", fmt.Errorf("%w: completed upload size does not match durable size", ErrInvalid)
	}
	if info.Size() == 0 {
		return "", fmt.Errorf("%w: completed upload is empty", ErrInvalid)
	}

	return sourcePath, nil
}

func validateLocalDir(name string, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("%w: %s is required", ErrInvalid, name)
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%w: %s must be absolute", ErrInvalid, name)
	}
	clean := filepath.Clean(dir)
	info, err := os.Stat(clean)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %s does not exist", ErrInvalid, name)
		}

		return "", fmt.Errorf("stat %s: %w", name, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: %s must be a directory", ErrInvalid, name)
	}

	return clean, nil
}

func sameFilesystem(a string, b string) (bool, error) {
	aInfo, err := os.Stat(a)
	if err != nil {
		return false, fmt.Errorf("stat upload dir filesystem: %w", err)
	}
	bInfo, err := os.Stat(b)
	if err != nil {
		return false, fmt.Errorf("stat working dir filesystem: %w", err)
	}
	aStat, aOK := aInfo.Sys().(*syscall.Stat_t)
	bStat, bOK := bInfo.Sys().(*syscall.Stat_t)
	if !aOK || !bOK {
		return true, nil
	}

	return aStat.Dev == bStat.Dev, nil
}

func validateMoveSupport(uploadDir string, workingDir string) error {
	probe, err := os.CreateTemp(uploadDir, ".imgsrv-realm-probe-*")
	if err != nil {
		return fmt.Errorf("create move probe: %w", err)
	}
	probePath := probe.Name()
	if _, err := probe.WriteString("probe"); err != nil {
		_ = probe.Close()
		_ = os.Remove(probePath)
		return fmt.Errorf("write move probe: %w", err)
	}
	if err := probe.Close(); err != nil {
		_ = os.Remove(probePath)
		return fmt.Errorf("close move probe: %w", err)
	}
	defer os.Remove(probePath)

	linkTarget := filepath.Join(workingDir, filepath.Base(probePath)+".link")
	if err := os.Link(probePath, linkTarget); err == nil {
		_ = os.Remove(linkTarget)
		return nil
	}

	renameTarget := filepath.Join(workingDir, filepath.Base(probePath)+".rename")
	if err := os.Rename(probePath, renameTarget); err == nil {
		_ = os.Remove(renameTarget)
		return nil
	}

	return fmt.Errorf("%w: upload dir and working dir do not support hardlink or rename", ErrInvalid)
}

func claimLocalFile(sourcePath string, targetPath string) error {
	if info, err := os.Lstat(targetPath); err == nil {
		return reuseMatchingWorkingSource(sourcePath, targetPath, info)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("stat working source: %w", err)
	}

	if err := os.Link(sourcePath, targetPath); err == nil {
		return nil
	}

	return copyLocalFile(sourcePath, targetPath)
}

func reuseMatchingWorkingSource(sourcePath string, targetPath string, info fs.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: existing working source is not a regular file", ErrConflict)
	}
	sourceDigest, sourceSize, err := digestLocalFile(sourcePath)
	if err != nil {
		return err
	}
	targetDigest, targetSize, err := digestLocalFile(targetPath)
	if err != nil {
		return err
	}
	if sourceDigest != targetDigest || sourceSize != targetSize {
		return fmt.Errorf("%w: existing working source does not match completed upload", ErrConflict)
	}

	return nil
}

func copyLocalFile(sourcePath string, targetPath string) error {
	source, err := os.Open(sourcePath)
	if err != nil {
		return fmt.Errorf("open local upload source: %w", err)
	}
	defer source.Close()

	target, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("claim local upload source: %w", err)
	}
	copied := false
	defer func() {
		if !copied {
			_ = os.Remove(targetPath)
		}
	}()
	if _, err := io.Copy(target, source); err != nil {
		_ = target.Close()
		return fmt.Errorf("copy local upload source: %w", err)
	}
	if err := target.Sync(); err != nil {
		_ = target.Close()
		return fmt.Errorf("sync working source: %w", err)
	}
	if err := target.Close(); err != nil {
		return fmt.Errorf("close working source: %w", err)
	}
	copied = true

	return nil
}

func digestLocalFile(path string) (cas.Digest, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("open working source: %w", err)
	}
	defer file.Close()

	hasher := sha256.New()
	sizeBytes, err := io.Copy(hasher, file)
	if err != nil {
		return "", 0, fmt.Errorf("digest working source: %w", err)
	}
	digest, err := cas.ParseSHA256Digest(hex.EncodeToString(hasher.Sum(nil)))
	if err != nil {
		return "", 0, fmt.Errorf("parse working source digest: %w", err)
	}

	return digest, sizeBytes, nil
}

func pathWithin(root string, child string) bool {
	relative, err := filepath.Rel(root, child)
	if err != nil {
		return false
	}
	if relative == "." {
		return true
	}
	if runtime.GOOS == "windows" && filepath.IsAbs(relative) {
		return false
	}

	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
