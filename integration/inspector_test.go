//go:build integration

package integration

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/datadir"
	"github.com/meigma/imgsrv/internal/intake"
	postgresstore "github.com/meigma/imgsrv/internal/store/postgres"
	sqlitestore "github.com/meigma/imgsrv/internal/store/sqlite"
)

type inspector struct {
	env   *environment
	store inspectedStore
}

type inspectedStore interface {
	catalog.Repository
	intake.Repository
	Close() error
}

func newInspector(t *testing.T, env *environment) *inspector {
	t.Helper()

	store, err := openInspectorStore(env)
	require.NoError(t, err)

	return &inspector{
		env:   env,
		store: store,
	}
}

func openInspectorStore(env *environment) (inspectedStore, error) {
	switch env.CatalogStore {
	case catalogStoreSQLite:
		return sqlitestore.Open(context.Background(), sqlitestore.Config{DataDir: env.DataDir})
	case catalogStorePostgres:
		return postgresstore.Open(context.Background(), postgresstore.Config{URL: env.PostgresURL})
	default:
		return nil, errors.New("unsupported catalog store " + string(env.CatalogStore))
	}
}

func (inspector *inspector) close(t *testing.T) {
	t.Helper()

	require.NoError(t, inspector.store.Close())
}

func (inspector *inspector) uploadSession(
	t *testing.T,
	id intake.UploadSessionID,
) intake.UploadSession {
	t.Helper()

	session, err := inspector.store.GetUploadSession(context.Background(), id)
	require.NoError(t, err)

	return session
}

func (inspector *inspector) publicationJob(
	t *testing.T,
	id catalog.JobID,
) catalog.PublicationJob {
	t.Helper()

	job, err := inspector.store.GetPublicationJob(context.Background(), id)
	require.NoError(t, err)

	return job
}

func (inspector *inspector) assertWorkingSource(
	t *testing.T,
	source catalog.AcceptedSourceArtifact,
	expected []byte,
) string {
	t.Helper()

	require.Equal(t, catalog.SourceLocationLocalPath, source.Location.Kind)
	hostPath := inspector.env.hostPath(source.Location.Value)
	actual, err := os.ReadFile(hostPath)
	require.NoError(t, err)
	assert.Equal(t, expected, actual)

	return hostPath
}

func (inspector *inspector) assertTusUploadCleaned(t *testing.T, uploadSessionID string) {
	t.Helper()

	uploadDir := filepath.Join(inspector.env.DataDir, "uploads", "tus")
	for _, candidate := range []string{uploadSessionID, uploadSessionID + ".info"} {
		_, err := os.Stat(filepath.Join(uploadDir, candidate))
		require.True(t, errors.Is(err, fs.ErrNotExist), "expected tus backend file %q to be cleaned", candidate)
	}
}

func (inspector *inspector) assertNoCASBlobs(t *testing.T) {
	t.Helper()

	casDir := filepath.Join(datadir.New(inspector.env.DataDir).CASDir(), "sha256")
	err := filepath.WalkDir(casDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".DS_Store") {
			return nil
		}

		return errors.New("unexpected CAS blob " + path)
	})
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	require.NoError(t, err)
}
