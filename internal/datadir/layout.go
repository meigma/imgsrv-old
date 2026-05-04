package datadir

import "path/filepath"

const (
	// DefaultDir is the local development data directory used when none is configured.
	DefaultDir = ".imgsrv"
)

// Layout resolves service-owned paths under a configured data directory.
type Layout struct {
	root string
}

// New constructs a data directory layout.
func New(root string) Layout {
	if root == "" {
		root = DefaultDir
	}

	return Layout{root: root}
}

// Root returns the configured data directory.
func (layout Layout) Root() string {
	return layout.root
}

// UploadDir returns the upload-backend-owned local scratch directory.
func (layout Layout) UploadDir() string {
	return filepath.Join(layout.root, "uploads")
}

// StorageDir returns the default shared filesystem image storage directory.
func (layout Layout) StorageDir() string {
	return filepath.Join(layout.root, "storage")
}

// CASDir returns the directory for immutable CAS blobs.
func (layout Layout) CASDir() string {
	return filepath.Join(layout.StorageDir(), "cas")
}
