package datadir

import "path/filepath"

const (
	// DefaultDir is the local development data directory used when none is configured.
	DefaultDir = ".imgsrv"

	databaseFileName = "imgsrv.db"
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

// StateDir returns the directory for durable service state.
func (layout Layout) StateDir() string {
	return filepath.Join(layout.root, "state")
}

// DatabasePath returns the SQLite database path.
func (layout Layout) DatabasePath() string {
	return filepath.Join(layout.StateDir(), databaseFileName)
}

// UploadDir returns the upload-backend-owned local scratch directory.
func (layout Layout) UploadDir() string {
	return filepath.Join(layout.root, "uploads")
}

// WorkingDir returns the imgsrv/job-owned local processing directory.
func (layout Layout) WorkingDir() string {
	return filepath.Join(layout.root, "working")
}

// CASDir returns the directory for immutable CAS blobs.
func (layout Layout) CASDir() string {
	return filepath.Join(layout.root, "cas")
}
