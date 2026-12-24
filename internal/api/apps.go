package api

import (
	"bytes"
	"net/http"
	"time"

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

	// The Android app: for the ones installed to update from, and to install it the first time.
	mux.HandleFunc("GET /api/v1/apps/android", func(w http.ResponseWriter, r *http.Request) {
		info, err := clientapp.AndroidInfo()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "the Android app is missing from this server")
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		writeJSON(w, http.StatusOK, map[string]any{
			"version": info.Version, "size": len(clientapp.Android), "url": "/api/v1/apps/android/Reelyard.apk",
		})
	})
	mux.HandleFunc("GET /api/v1/apps/android/Reelyard.apk", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		w.Header().Set("Content-Disposition", `attachment; filename="Reelyard.apk"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(clientapp.Android))
	})
}
