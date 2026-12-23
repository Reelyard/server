package api

import (
	"net/http"

	"github.com/reelyard/server/internal/clientapp"
)

// The newest TV app, for the ones already installed to update themselves
// from. Public: it is the same for everyone, and signed.
func (s *Server) routesApps(mux *http.ServeMux) {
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
