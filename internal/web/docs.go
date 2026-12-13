package web

import (
	"net/http"

	"github.com/swaggest/swgui/v5/static"
	"github.com/vearutop/statigz"
)

//go:generate go test -run=^TestOpenAPIDocument$ -count=1 -update-openapi

var swaggerUI = http.StripPrefix("/docs", statigz.FileServer(static.FS))

// Serve only these public files, after the host and origin checks. Never route
// arbitrary paths into the application or the Swagger UI distribution.
func serveDocs(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	switch r.URL.Path {
	case "/openapi.json":
		w.Header().Set("Content-Type", "application/json")
		http.ServeFileFS(w, r, files, "static/openapi.json")
	case "/docs/":
		http.ServeFileFS(w, r, files, "static/docs.html")
	case "/docs/init.js":
		http.ServeFileFS(w, r, files, "static/docs.js")
	case "/docs/swagger-ui-bundle.js", "/docs/swagger-ui.css":
		swaggerUI.ServeHTTP(w, r)
	default:
		return false
	}
	return true
}
