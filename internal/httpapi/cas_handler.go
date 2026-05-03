package httpapi

import (
	"io"
	"net/http"
	"time"

	"github.com/meigma/imgsrv/internal/storage"
)

const (
	immutableCacheControl = "public, max-age=31536000, immutable"
	octetStreamMediaType  = "application/octet-stream"
)

func serveCASBlob(store storage.Store) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		digest, err := storage.ParseSHA256Digest(request.PathValue("digest"))
		if err != nil || request.PathValue("prefix") != digest.Shard() {
			http.NotFound(writer, request)

			return
		}

		reader, _, err := store.OpenPublishedImage(request.Context(), digest)
		if err != nil {
			if storage.IsNotFound(err) || storage.IsInvalid(err) {
				http.NotFound(writer, request)

				return
			}

			http.Error(writer, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)

			return
		}
		defer closeBlob(reader)
		readSeeker, ok := reader.(io.ReadSeeker)
		if !ok {
			http.Error(writer, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)

			return
		}

		writer.Header().Set("Cache-Control", immutableCacheControl)
		writer.Header().Set("Content-Type", octetStreamMediaType)
		writer.Header().Set("ETag", `"`+digest.String()+`"`)
		http.ServeContent(writer, request, digest.String(), time.Time{}, readSeeker)
	}
}

func closeBlob(file interface{ Close() error }) {
	_ = file.Close()
}
