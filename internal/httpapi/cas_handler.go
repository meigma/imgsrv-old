package httpapi

import (
	"net/http"
	"time"

	"github.com/meigma/imgsrv/internal/cas"
)

const (
	immutableCacheControl = "public, max-age=31536000, immutable"
	octetStreamMediaType  = "application/octet-stream"
)

func serveCASBlob(store *cas.Store) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		digest, err := cas.ParseSHA256Digest(request.PathValue("digest"))
		if err != nil || request.PathValue("prefix") != digest.Shard() {
			http.NotFound(writer, request)

			return
		}

		file, err := store.OpenBlob(digest)
		if err != nil {
			if cas.IsNotFound(err) || cas.IsNonRegular(err) || cas.IsInvalidDigest(err) {
				http.NotFound(writer, request)

				return
			}

			http.Error(writer, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)

			return
		}
		defer closeBlob(file)

		writer.Header().Set("Cache-Control", immutableCacheControl)
		writer.Header().Set("Content-Type", octetStreamMediaType)
		writer.Header().Set("ETag", `"`+digest.String()+`"`)
		http.ServeContent(writer, request, digest.String(), time.Time{}, file)
	}
}

func closeBlob(file interface{ Close() error }) {
	_ = file.Close()
}
