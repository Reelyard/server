package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/reelyard/server/internal/music"
	"github.com/reelyard/server/internal/store"
)

func (s *Server) routesMusic(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/music", s.authed(s.listMusic))
	mux.Handle("GET /api/v1/music/status", s.authed(s.musicStatus))
	mux.Handle("GET /api/v1/music/albums/{id}", s.authed(s.musicAlbum))
	mux.Handle("GET /api/v1/music/albums/{id}/cover", s.authed(s.musicCover))
	mux.Handle("POST /api/v1/music/scan", s.authed(s.musicScan))
	mux.Handle("POST /api/v1/music/import", s.authed(s.musicImport))
	mux.Handle("PUT /api/v1/music/uploads/{batch}", s.authed(s.musicUpload))
	mux.Handle("POST /api/v1/music/uploads/{batch}", s.authed(s.musicUploadDone))
	mux.Handle("PUT /api/v1/settings/music", s.authed(s.putMusicSettings))
}

func (s *Server) listMusic(w http.ResponseWriter, r *http.Request) {
	albums, err := s.Store.ListMusicAlbums(r.Context())
	if err != nil {
		s.internal(w, "list music", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": albums, "status": s.Music.Status(r.Context())})
}

func (s *Server) musicStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Music.Status(r.Context()))
}

// albumFor loads the album a request names, answering 404 itself.
func (s *Server) albumFor(w http.ResponseWriter, r *http.Request) *store.MusicAlbum {
	id, ok := pathID(w, r)
	if !ok {
		return nil
	}
	a, err := s.Store.GetMusicAlbum(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such album")
		return nil
	}
	if err != nil {
		s.internal(w, "get album", err)
		return nil
	}
	return a
}

func (s *Server) musicAlbum(w http.ResponseWriter, r *http.Request) {
	a := s.albumFor(w, r)
	if a == nil {
		return
	}
	tracks, err := s.Store.ListMusicTracks(r.Context(), a.ID)
	if err != nil {
		s.internal(w, "list tracks", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"album": a, "tracks": tracks})
}

func (s *Server) musicCover(w http.ResponseWriter, r *http.Request) {
	a := s.albumFor(w, r)
	if a == nil {
		return
	}
	typ := map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp"}[strings.ToLower(filepath.Ext(a.Cover))]
	if typ == "" {
		writeError(w, http.StatusNotFound, "this album has no cover")
		return
	}
	f, err := os.OpenInRoot(s.Config.LibraryDir, filepath.FromSlash(a.Cover))
	if err != nil {
		writeError(w, http.StatusNotFound, "the cover isn't in the library any more")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "the cover isn't in the library any more")
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Cache-Control", "private, no-cache") // kept, but checked for a newer one
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

func (s *Server) musicScan(w http.ResponseWriter, r *http.Request) {
	s.Music.Rescan()
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) musicErr(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, music.ErrBadUpload):
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
	case errors.Is(err, music.ErrNoFolder):
		writeError(w, http.StatusNotFound, capitalize(err.Error())+".")
	case errors.Is(err, music.ErrNoRoom):
		writeError(w, http.StatusInsufficientStorage, capitalize(err.Error())+".")
	default:
		s.internal(w, what, err)
	}
}

// musicImport files a folder of the import folder at once, under the artist
// and album given for songs whose tags don't say.
func (s *Server) musicImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folder string `json:"folder"`
		music.Names
	}
	if !decode(w, r, &body) {
		return
	}
	body.Artist, body.Album = strings.TrimSpace(body.Artist), strings.TrimSpace(body.Album)
	if body.Artist == "" || body.Album == "" || len(body.Artist) > 300 || len(body.Album) > 300 {
		writeError(w, http.StatusBadRequest, "Give the artist and the album.")
		return
	}
	if body.Year != 0 && (body.Year < 1000 || body.Year > 2999) {
		writeError(w, http.StatusBadRequest, "The year must have four digits.")
		return
	}
	if err := s.Music.ImportAs(body.Folder, body.Names); err != nil {
		s.musicErr(w, "import music", err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) musicUpload(w http.ResponseWriter, r *http.Request) {
	if err := s.Music.SaveUpload(r.PathValue("batch"), r.URL.Query().Get("path"), r.Body, r.ContentLength); err != nil {
		if r.Context().Err() != nil {
			return // the browser went away
		}
		s.musicErr(w, "upload music", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) musicUploadDone(w http.ResponseWriter, r *http.Request) {
	if err := s.Music.FinishUpload(r.PathValue("batch")); err != nil {
		s.musicErr(w, "finish upload", err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) putMusicSettings(w http.ResponseWriter, r *http.Request) {
	set := music.LoadSettings(r.Context(), s.Store)
	if !decode(w, r, &set) {
		return
	}
	if err := s.Music.SaveSettings(r.Context(), set); err != nil {
		s.internal(w, "save music settings", err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}
