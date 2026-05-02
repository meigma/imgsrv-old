package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
	"github.com/meigma/imgsrv/internal/upload"
)

const (
	jsonMediaType                     = "application/json"
	invalidUploadProblemType          = "https://imgsrv.meigma.dev/problems/invalid-upload"
	uploadTooLargeProblemType         = "https://imgsrv.meigma.dev/problems/upload-too-large"
	activePublicationProblemType      = "https://imgsrv.meigma.dev/problems/active-publication"
	uploadNotFoundProblemType         = "https://imgsrv.meigma.dev/problems/upload-not-found"
	uploadInternalErrorProblemType    = "https://imgsrv.meigma.dev/problems/upload-internal-error"
	defaultUploadInternalErrorMessage = "The upload could not be accepted."
	maxUploadMetadataBytes            = 1 << 20
)

type createImageRequest struct {
	ReleaseName  string              `json:"release_name"`
	Version      string              `json:"version"`
	OS           string              `json:"os"`
	Architecture string              `json:"architecture"`
	Variant      string              `json:"variant"`
	Format       catalog.ImageFormat `json:"format,omitempty"`
}

type createImageResponse struct {
	UploadSessionID   string                    `json:"upload_session_id"`
	State             intake.UploadSessionState `json:"state"`
	ExpiresAt         time.Time                 `json:"expires_at"`
	TusCreationURL    string                    `json:"tus_creation_url"`
	TusUploadMetadata string                    `json:"tus_upload_metadata"`
	TusMetadata       map[string]string         `json:"tus_metadata"`
	Identity          createImageIdentity       `json:"identity"`
	Format            catalog.ImageFormat       `json:"format"`
}

type uploadSessionResponse struct {
	UploadSessionID string                    `json:"upload_session_id"`
	State           intake.UploadSessionState `json:"state"`
	ExpiresAt       time.Time                 `json:"expires_at"`
	JobID           string                    `json:"job_id,omitempty"`
	JobURL          string                    `json:"job_url,omitempty"`
}

type createImageIdentity struct {
	ReleaseName  string `json:"release_name"`
	Version      string `json:"version"`
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

func createImage(uploads PublicationUploadService, tusCreationURL string) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if !isJSONRequest(request) {
			writeProblem(writer, request, Problem{
				Type:     invalidUploadProblemType,
				Title:    http.StatusText(http.StatusBadRequest),
				Status:   http.StatusBadRequest,
				Detail:   "POST /api/images requires application/json.",
				Instance: request.URL.RequestURI(),
			})

			return
		}

		input, err := readCreateImageRequest(request)
		if err != nil {
			writeUploadProblem(writer, request, err)

			return
		}
		created, err := uploads.Create(request.Context(), input)
		if err != nil {
			writeUploadProblem(writer, request, err)

			return
		}

		metadata := map[string]string{
			intake.UploadMetadataSessionID: string(created.Session.ID),
		}
		sessionURL := "/api/uploads/" + url.PathEscape(string(created.Session.ID))
		writer.Header().Set("Content-Type", jsonMediaType)
		writer.Header().Set("Location", sessionURL)
		writer.WriteHeader(http.StatusAccepted)

		_ = json.NewEncoder(writer).Encode(createImageResponse{
			UploadSessionID:   string(created.Session.ID),
			State:             created.Session.State,
			ExpiresAt:         created.Session.ExpiresAt,
			TusCreationURL:    tusCreationURL,
			TusUploadMetadata: serializeTusMetadata(metadata),
			TusMetadata:       metadata,
			Identity: createImageIdentity{
				ReleaseName:  created.Session.Intent.Identity.ReleaseName,
				Version:      created.Session.Intent.Identity.Version,
				OS:           created.Session.Intent.Identity.OS,
				Architecture: created.Session.Intent.Identity.Architecture,
				Variant:      created.Session.Intent.Identity.Variant,
			},
			Format: created.Session.Intent.Format,
		})
	}
}

func getUploadSession(uploads PublicationUploadService) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		sessionID := intake.UploadSessionID(request.PathValue("upload_session_id"))
		status, err := uploads.Get(request.Context(), sessionID)
		if err != nil {
			writeUploadProblem(writer, request, err)

			return
		}

		response := uploadSessionResponse{
			UploadSessionID: string(status.Session.ID),
			State:           status.Session.State,
			ExpiresAt:       status.Session.ExpiresAt,
		}
		if status.Session.JobID != "" {
			response.JobID = string(status.Session.JobID)
			response.JobURL = "/api/jobs/" + url.PathEscape(string(status.Session.JobID))
		}

		writer.Header().Set("Content-Type", jsonMediaType)
		writer.WriteHeader(http.StatusOK)

		_ = json.NewEncoder(writer).Encode(response)
	}
}

func readCreateImageRequest(request *http.Request) (upload.CreateInput, error) {
	payload, err := io.ReadAll(io.LimitReader(request.Body, maxUploadMetadataBytes+1))
	if err != nil {
		return upload.CreateInput{}, fmt.Errorf("%w: read metadata json: %w", upload.ErrInvalidInput, err)
	}
	if len(payload) > maxUploadMetadataBytes {
		return upload.CreateInput{}, fmt.Errorf(
			"%w: metadata body exceeds %d bytes",
			upload.ErrInvalidInput,
			maxUploadMetadataBytes,
		)
	}
	if len(strings.TrimSpace(string(payload))) == 0 {
		return upload.CreateInput{}, fmt.Errorf("%w: metadata body is empty", upload.ErrInvalidInput)
	}

	var body createImageRequest
	if err := json.Unmarshal(payload, &body); err != nil {
		return upload.CreateInput{}, fmt.Errorf("%w: decode metadata json: %w", upload.ErrInvalidInput, err)
	}

	return upload.CreateInput{
		ReleaseName:         body.ReleaseName,
		Version:             body.Version,
		OS:                  body.OS,
		Architecture:        body.Architecture,
		Variant:             body.Variant,
		Format:              body.Format,
		PublishMetadataJSON: string(payload),
	}, nil
}

func isJSONRequest(request *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil {
		return false
	}

	return mediaType == jsonMediaType
}

func serializeTusMetadata(metadata map[string]string) string {
	parts := make([]string, 0, len(metadata))
	for key, value := range metadata {
		parts = append(parts, key+" "+base64.StdEncoding.EncodeToString([]byte(value)))
	}

	return strings.Join(parts, ",")
}

func writeUploadProblem(writer http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, upload.ErrInvalidInput), errors.Is(err, intake.ErrInvalid):
		writeProblem(writer, request, Problem{
			Type:     invalidUploadProblemType,
			Title:    http.StatusText(http.StatusBadRequest),
			Status:   http.StatusBadRequest,
			Detail:   err.Error(),
			Instance: request.URL.RequestURI(),
		})
	case errors.Is(err, upload.ErrTooLarge):
		writeProblem(writer, request, Problem{
			Type:     uploadTooLargeProblemType,
			Title:    http.StatusText(http.StatusRequestEntityTooLarge),
			Status:   http.StatusRequestEntityTooLarge,
			Detail:   err.Error(),
			Instance: request.URL.RequestURI(),
		})
	case errors.Is(err, intake.ErrNotFound):
		writeProblem(writer, request, Problem{
			Type:     uploadNotFoundProblemType,
			Title:    http.StatusText(http.StatusNotFound),
			Status:   http.StatusNotFound,
			Detail:   err.Error(),
			Instance: request.URL.RequestURI(),
		})
	case errors.Is(err, catalog.ErrActivePublication), errors.Is(err, intake.ErrConflict):
		writeProblem(writer, request, Problem{
			Type:     activePublicationProblemType,
			Title:    http.StatusText(http.StatusConflict),
			Status:   http.StatusConflict,
			Detail:   err.Error(),
			Instance: request.URL.RequestURI(),
		})
	default:
		writeProblem(writer, request, Problem{
			Type:     uploadInternalErrorProblemType,
			Title:    http.StatusText(http.StatusInternalServerError),
			Status:   http.StatusInternalServerError,
			Detail:   defaultUploadInternalErrorMessage,
			Instance: request.URL.RequestURI(),
		})
	}
}
