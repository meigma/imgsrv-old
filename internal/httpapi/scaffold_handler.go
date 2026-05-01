package httpapi

import "net/http"

const notImplementedProblemType = "https://imgsrv.meigma.dev/problems/not-implemented"

func notImplemented(writer http.ResponseWriter, request *http.Request) {
	writeProblem(writer, request, Problem{
		Type:     notImplementedProblemType,
		Title:    http.StatusText(http.StatusNotImplemented),
		Status:   http.StatusNotImplemented,
		Detail:   "This endpoint is scaffolded but not implemented yet.",
		Instance: request.URL.RequestURI(),
	})
}
