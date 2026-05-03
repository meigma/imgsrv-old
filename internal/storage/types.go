package storage

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	pendingImageKeyPrefix = "ingress/jobs"
	pendingImageFilename  = "source.qcow2"

	pendingImageRefSegmentCount = 4
	pendingImageJobIDSegment    = 2
)

var pendingJobIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// UploadedImage is a node-local completed upload owned by the upload transport.
//
// UploadedImage is the only storage lifecycle type that may contain a local
// filesystem path. Workers should not schedule work from UploadedImage values;
// callers must first accept them into shared pending storage.
type UploadedImage struct {
	// LocalPath is the absolute node-local path to the completed upload bytes.
	LocalPath string
}

// Validate verifies that the uploaded image can be read from node-local storage.
func (image UploadedImage) Validate() error {
	if strings.TrimSpace(image.LocalPath) == "" {
		return fmt.Errorf("%w: uploaded image local path is required", ErrInvalid)
	}
	if strings.ContainsRune(image.LocalPath, '\x00') {
		return fmt.Errorf("%w: uploaded image local path contains NUL", ErrInvalid)
	}
	if !filepath.IsAbs(image.LocalPath) {
		return fmt.Errorf("%w: uploaded image local path must be absolute", ErrInvalid)
	}

	return nil
}

// PendingImageRef is a durable shared-storage key for an unpublished ingress object.
type PendingImageRef string

// PendingImageRefForJob returns the shared pending-image reference for a job.
func PendingImageRefForJob(jobID string) (PendingImageRef, error) {
	if err := validatePendingJobID(jobID); err != nil {
		return "", err
	}

	return PendingImageRef(path.Join(pendingImageKeyPrefix, jobID, pendingImageFilename)), nil
}

// ParsePendingImageRef validates a durable pending-image key.
func ParsePendingImageRef(key string) (PendingImageRef, error) {
	ref := PendingImageRef(key)
	if err := ref.Validate(); err != nil {
		return "", err
	}

	return ref, nil
}

// Validate verifies that the reference is the canonical pending ingress key shape.
func (ref PendingImageRef) Validate() error {
	key := ref.Key()
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("%w: pending image ref is required", ErrInvalid)
	}
	if strings.ContainsRune(key, '\x00') {
		return fmt.Errorf("%w: pending image ref contains NUL", ErrInvalid)
	}
	if path.IsAbs(key) || path.Clean(key) != key {
		return fmt.Errorf("%w: invalid pending image ref %q", ErrInvalid, key)
	}

	segments := strings.Split(key, "/")
	if len(segments) != pendingImageRefSegmentCount ||
		segments[0] != "ingress" ||
		segments[1] != "jobs" ||
		segments[3] != pendingImageFilename {
		return fmt.Errorf("%w: invalid pending image ref %q", ErrInvalid, key)
	}
	if err := validatePendingJobID(segments[pendingImageJobIDSegment]); err != nil {
		return err
	}

	return nil
}

// Key returns the slash-separated shared-storage key for this pending image.
func (ref PendingImageRef) Key() string {
	return string(ref)
}

// JobID returns the job identifier embedded in the pending image reference.
func (ref PendingImageRef) JobID() string {
	segments := strings.Split(ref.Key(), "/")
	if len(segments) != pendingImageRefSegmentCount {
		return ""
	}

	return segments[pendingImageJobIDSegment]
}

// PendingImage is a shared backend ingress object readable by any worker.
type PendingImage struct {
	// Ref is the durable shared-storage reference for this pending image.
	Ref PendingImageRef

	// Digest is the sha256 digest of the pending image bytes.
	Digest Digest

	// SizeBytes is the pending image size in bytes.
	SizeBytes int64

	// Key is the slash-separated shared-storage key for this pending image.
	Key string
}

// Validate verifies that the pending image metadata is internally consistent.
func (image PendingImage) Validate() error {
	if err := image.Ref.Validate(); err != nil {
		return err
	}
	if err := image.Digest.Validate(); err != nil {
		return err
	}
	if image.SizeBytes < 0 {
		return fmt.Errorf("%w: pending image size bytes must be non-negative", ErrInvalid)
	}
	if image.Key != image.Ref.Key() {
		return fmt.Errorf("%w: pending image key must match ref", ErrInvalid)
	}

	return nil
}

// PublishedImage is a verified immutable final CAS object.
//
// PublishedImage values describe bytes that are safe for catalog visibility
// only after the caller commits the corresponding catalog/database state.
type PublishedImage struct {
	// Digest is the sha256 digest addressed by the published CAS key.
	Digest Digest

	// SizeBytes is the published image size in bytes.
	SizeBytes int64

	// Key is the slash-separated shared-storage key for the published CAS object.
	Key string
}

// Validate verifies that the published image metadata is internally consistent.
func (image PublishedImage) Validate() error {
	if err := image.Digest.Validate(); err != nil {
		return err
	}
	if image.SizeBytes < 0 {
		return fmt.Errorf("%w: published image size bytes must be non-negative", ErrInvalid)
	}
	expectedKey, err := PublishedImageKey(image.Digest)
	if err != nil {
		return err
	}
	if image.Key != expectedKey {
		return fmt.Errorf("%w: published image key must match digest", ErrInvalid)
	}

	return nil
}

// AcceptUploadedImageInput accepts a node-local uploaded image into shared pending storage.
type AcceptUploadedImageInput struct {
	// JobID identifies the durable job that owns the pending ingress object.
	JobID string

	// Uploaded is the node-local completed upload to copy into shared storage.
	Uploaded UploadedImage

	// ExpectedDigest optionally requires the uploaded bytes to match a known digest.
	ExpectedDigest Digest
}

func (input AcceptUploadedImageInput) validate() error {
	if err := validatePendingJobID(input.JobID); err != nil {
		return err
	}
	if err := input.Uploaded.Validate(); err != nil {
		return err
	}
	if input.ExpectedDigest != "" {
		if err := input.ExpectedDigest.Validate(); err != nil {
			return err
		}
	}

	return nil
}

// PublishPendingImageInput finalizes a pending image into immutable CAS storage.
type PublishPendingImageInput struct {
	// Pending identifies the shared pending image to publish.
	Pending PendingImageRef

	// Digest is the digest-addressed final CAS identity expected for the pending bytes.
	Digest Digest
}

func (input PublishPendingImageInput) validate() error {
	if err := input.Pending.Validate(); err != nil {
		return err
	}
	if err := input.Digest.Validate(); err != nil {
		return err
	}

	return nil
}

func validatePendingJobID(jobID string) error {
	if !pendingJobIDPattern.MatchString(jobID) {
		return fmt.Errorf("%w: invalid pending image job id %q", ErrInvalid, jobID)
	}

	return nil
}
