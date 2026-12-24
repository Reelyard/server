package api

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/reelyard/server/internal/engine"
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
	mux.Handle("POST /api/v1/music/torrents", s.authed(s.musicTorrent))
	mux.Handle("GET /api/v1/music/archive", s.authed(s.musicArchiveSearch))
	mux.Handle("POST /api/v1/music/archive", s.authed(s.musicArchiveGet))
	mux.Handle("DELETE /api/v1/music/archive/{item}", s.authed(s.musicArchiveCancel))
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
	case errors.Is(err, music.ErrNotOffered), errors.Is(err, music.ErrNoTools):
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
	case errors.Is(err, music.ErrArchive):
		s.Log.Info(what, "err", err)
		writeError(w, http.StatusBadGateway, capitalize(music.ErrArchive.Error())+".")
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

// musicTorrent downloads a torrent for the music library: a .torrent file as
// the body, or JSON with a magnet link.
func (s *Server) musicTorrent(w http.ResponseWriter, r *http.Request) {
	if !s.Music.Status(r.Context()).Tools {
		s.musicErr(w, "add torrent", music.ErrNoTools)
		return
	}
	var req engine.AddRequest
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body struct {
			Magnet string `json:"magnet"`
		}
		if !decode(w, r, &body) {
			return
		}
		req, err = engine.ParseMagnet(body.Magnet)
	} else {
		b, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, 10<<20))
		if rerr != nil {
			writeError(w, http.StatusBadRequest, "That file is too big to be a .torrent file.")
			return
		}
		var files []string
		req, files, err = engine.ParseTorrent(b)
		if err == nil && !music.HasMusic(files) {
			writeError(w, http.StatusBadRequest, "There is no music in that torrent.")
			return
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	req.TitleType = store.TitleMusic
	st, err := s.Engine.Add(r.Context(), req)
	if err != nil {
		if errors.Is(err, engine.ErrDuplicate) {
			writeError(w, http.StatusConflict, "This torrent is already in your downloads.")
			return
		}
		s.downloadErr(w, "add torrent", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"download": st})
}

func (s *Server) musicArchiveSearch(w http.ResponseWriter, r *http.Request) {
	albums, total, err := s.Music.SearchArchive(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		if r.Context().Err() == nil {
			s.musicErr(w, "search the Internet Archive", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": albums, "total": total})
}

func (s *Server) musicArchiveGet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID     string `json:"id"`
		Format string `json:"format"`
		Artist string `json:"artist"` // to show until the Archive says
		Title  string `json:"title"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := s.Music.FetchArchive(r.Context(), music.Fetch{ID: body.ID, Format: body.Format, Artist: body.Artist, Title: body.Title}); err != nil {
		s.musicErr(w, "download from the Internet Archive", err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) musicArchiveCancel(w http.ResponseWriter, r *http.Request) {
	s.Music.CancelFetch(r.Context(), r.PathValue("item"))
	w.WriteHeader(http.StatusNoContent)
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
