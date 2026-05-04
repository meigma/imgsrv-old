package datadir

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewUsesDefaultRootWhenEmpty(t *testing.T) {
	layout := New("")

	assert.Equal(t, DefaultDir, layout.Root())
	assert.Equal(t, filepath.Join(DefaultDir, "uploads"), layout.UploadDir())
	assert.Equal(t, filepath.Join(DefaultDir, "storage"), layout.StorageDir())
	assert.Equal(t, filepath.Join(DefaultDir, "storage", "cas"), layout.CASDir())
}

func TestNewResolvesConfiguredRoot(t *testing.T) {
	layout := New("/data/imgsrv")

	assert.Equal(t, "/data/imgsrv", layout.Root())
	assert.Equal(t, filepath.Join("/data/imgsrv", "uploads"), layout.UploadDir())
	assert.Equal(t, filepath.Join("/data/imgsrv", "storage"), layout.StorageDir())
	assert.Equal(t, filepath.Join("/data/imgsrv", "storage", "cas"), layout.CASDir())
}
