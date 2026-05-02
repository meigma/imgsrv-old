package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
	"github.com/meigma/imgsrv/internal/upload"
)

const (
	jsonMediaType                     = "application/json"
	invalidUploadProblemType          = "https://imgsrv.meigma.dev/problems/invalid-upload"
	uploadTooLargeProblemType         = "https://imgsrv.meigma.dev/problems/upload-too-large"
	activePublicationProblemType      = "https://imgsrv.meigma.dev/problems/active-publication"
	uploadInternalErrorProblemType    = "https://imgsrv.meigma.dev/problems/upload-internal-error"
	defaultUploadInternalErrorMessage = "The upload could not be accepted."
)

type createImageResponse struct {
	JobID          string              `json:"job_id"`
	JobURL         string              `json:"job_url"`
	State          catalog.JobState    `json:"state"`
	Phase          catalog.JobPhase    `json:"phase"`
	Identity       createImageIdentity `json:"identity"`
	Format         catalog.ImageFormat `json:"format"`
	SourceFilename string              `json:"source_filename"`
	SourceSHA256   string              `json:"source_sha256"`
	SizeBytes      int64               `json:"size_bytes"`
}

type createImageIdentity struct {
	ReleaseName  string `json:"release_name"`
	Version      string `json:"version"`
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

func createImage(uploads PublicationUploadService) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		reader, err := request.MultipartReader()
		if err != nil {
			writeProblem(writer, request, Problem{
				Type:     invalidUploadProblemType,
				Title:    http.StatusText(http.StatusBadRequest),
				Status:   http.StatusBadRequest,
				Detail:   "POST /api/images requires multipart/form-data.",
				Instance: request.URL.RequestURI(),
			})

			return
		}

		accepted, err := uploads.Accept(request.Context(), reader)
		if err != nil {
			writeUploadProblem(writer, request, err)

			return
		}

		jobURL := "/api/jobs/" + url.PathEscape(string(accepted.Job.ID))
		writer.Header().Set("Content-Type", jsonMediaType)
		writer.Header().Set("Location", jobURL)
		writer.WriteHeader(http.StatusAccepted)

		_ = json.NewEncoder(writer).Encode(createImageResponse{
			JobID:  string(accepted.Job.ID),
			JobURL: jobURL,
			State:  accepted.Job.State,
			Phase:  accepted.Job.Phase,
			Identity: createImageIdentity{
				ReleaseName:  accepted.Job.Identity.ReleaseName,
				Version:      accepted.Job.Identity.Version,
				OS:           accepted.Job.Identity.OS,
				Architecture: accepted.Job.Identity.Architecture,
				Variant:      accepted.Job.Identity.Variant,
			},
			Format:         accepted.Job.Format,
			SourceFilename: accepted.Source.SourceFilename,
			SourceSHA256:   accepted.Source.SourceSHA256.String(),
			SizeBytes:      accepted.Source.SizeBytes,
		})
	}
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
