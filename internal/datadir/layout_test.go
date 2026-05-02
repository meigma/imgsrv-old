package datadir

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewUsesDefaultRootWhenEmpty(t *testing.T) {
	layout := New("")

	assert.Equal(t, DefaultDir, layout.Root())
	assert.Equal(t, filepath.Join(DefaultDir, "state"), layout.StateDir())
	assert.Equal(t, filepath.Join(DefaultDir, "state", databaseFileName), layout.DatabasePath())
	assert.Equal(t, filepath.Join(DefaultDir, "uploads"), layout.UploadDir())
	assert.Equal(t, filepath.Join(DefaultDir, "working"), layout.WorkingDir())
	assert.Equal(t, filepath.Join(DefaultDir, "cas"), layout.CASDir())
}

func TestNewResolvesConfiguredRoot(t *testing.T) {
	layout := New("/data/imgsrv")

	assert.Equal(t, "/data/imgsrv", layout.Root())
	assert.Equal(t, filepath.Join("/data/imgsrv", "state"), layout.StateDir())
	assert.Equal(t, filepath.Join("/data/imgsrv", "state", databaseFileName), layout.DatabasePath())
	assert.Equal(t, filepath.Join("/data/imgsrv", "uploads"), layout.UploadDir())
	assert.Equal(t, filepath.Join("/data/imgsrv", "working"), layout.WorkingDir())
	assert.Equal(t, filepath.Join("/data/imgsrv", "cas"), layout.CASDir())
}
