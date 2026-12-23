package api

import (
	"net/http"

	"github.com/reelyard/server/internal/clientapp"
)

// The Reelyard app itself. Public: it is the same for everyone, and pairs like
// any other device before it shows anything.
func (s *Server) routesApps(mux *http.ServeMux) {
	// For browsers. /watch goes to /watch/.
	mux.Handle("/watch/", http.StripPrefix("/watch", uiHandler(clientapp.Web())))

	// For the TV apps already installed, which update themselves from it.
	mux.HandleFunc("GET /api/v1/apps/tizen", func(w http.ResponseWriter, r *http.Request) {
		info, err := clientapp.TizenInfo()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "the TV app is missing from this server")
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		writeJSON(w, http.StatusOK, map[string]any{
			"version": info.Version, "signature": info.Signature,
			"size": len(clientapp.Tizen), "url": "/api/v1/apps/tizen/app.js",
		})
	})
	mux.HandleFunc("GET /api/v1/apps/tizen/app.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(clientapp.Tizen)
	})
}
