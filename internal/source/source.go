// Package source reads accepted source artifacts and imports them into CAS.
package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

// ErrUnsupportedLocationKind means the source artifact uses a storage kind this package cannot read.
var ErrUnsupportedLocationKind = errors.New("source: unsupported location kind")

// LocalReader opens accepted source artifacts stored at local filesystem paths.
type LocalReader struct{}

// Open opens a local source artifact for reading.
func (reader LocalReader) Open(
	ctx context.Context,
	artifact catalog.AcceptedSourceArtifact,
) (io.ReadCloser, error) {
	sourcePath, err := localPath(ctx, artifact)
	if err != nil {
		return nil, err
	}
	if regularErr := rejectNonRegularSource(sourcePath); regularErr != nil {
		return nil, regularErr
	}

	file, err := os.Open(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("open local source %q: %w", sourcePath, err)
	}

	return file, nil
}

// ImportToCAS imports an accepted source artifact into immutable CAS storage.
func ImportToCAS(
	ctx context.Context,
	store cas.Store,
	artifact catalog.AcceptedSourceArtifact,
) (cas.BlobInfo, error) {
	sourcePath, err := localPath(ctx, artifact)
	if err != nil {
		return cas.BlobInfo{}, err
	}
	if store == nil {
		return cas.BlobInfo{}, errors.New("source: cas store is required")
	}

	return store.Promote(ctx, sourcePath, artifact.SourceSHA256)
}

func localPath(ctx context.Context, artifact catalog.AcceptedSourceArtifact) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	default:
	}

	if artifact.Location.Kind != catalog.SourceLocationLocalPath {
		return "", fmt.Errorf("%w: %q", ErrUnsupportedLocationKind, artifact.Location.Kind)
	}
	if err := artifact.Validate(); err != nil {
		return "", err
	}

	return artifact.Location.Value, nil
}

func rejectNonRegularSource(sourcePath string) error {
	info, err := os.Lstat(sourcePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("local source %q not found: %w", sourcePath, err)
		}

		return fmt.Errorf("stat local source %q: %w", sourcePath, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("local source %q is not a regular file", sourcePath)
	}

	return nil
}
