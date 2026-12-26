package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/reelyard/server/internal/auth"
	"github.com/reelyard/server/internal/music"
	"github.com/reelyard/server/internal/store"
)

// The music library for Reelyard's apps: listening, not managing (see music.go).

func (s *Server) routesMusicApps(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/library/music", s.watching(s.appMusic))
	mux.Handle("GET /api/v1/library/music/{id}", s.watching(s.appMusicAlbum))
	mux.HandleFunc("GET /api/v1/library/music/{id}/cover", s.appMusicCover) // signed link
	mux.HandleFunc("GET /api/v1/play/music/{id}", s.playMusic)              // signed link or signed in
}

// AppAlbum is an album as apps see it.
type AppAlbum struct {
	ID          int64     `json:"id"`
	Artist      string    `json:"artist"`
	Title       string    `json:"title"`
	Year        int       `json:"year,omitempty"`
	Cover       string    `json:"cover,omitempty"` // signed link
	Tracks      int       `json:"tracks"`
	DurationSec int       `json:"durationSec"`
	AddedAt     time.Time `json:"addedAt"`
}

// AppTrack is a song with a link that plays it.
type AppTrack struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Disc        int    `json:"disc,omitempty"`
	Track       int    `json:"track,omitempty"`
	DurationSec int    `json:"durationSec"`
	Codec       string `json:"codec"`
	ContentType string `json:"contentType"`
	URL         string `json:"url"` // signed like a video's play link
}

// mayListen: a viewer limited to some titles was given just those, so no music.
func mayListen(u *store.User) bool { return u.Viewer == nil || u.Viewer.AllTitles }

func coverKey(albumID int64) string { return "music:" + strconv.FormatInt(albumID, 10) }

func (s *Server) appAlbum(a *store.MusicAlbum) AppAlbum {
	out := AppAlbum{ID: a.ID, Artist: a.Artist, Title: a.Title, Year: a.Year, Tracks: a.Tracks, DurationSec: a.DurationSec, AddedAt: a.AddedAt}
	if a.Cover != "" {
		out.Cover = "/api/v1/library/music/" + strconv.FormatInt(a.ID, 10) + "/cover?sig=" + s.links.ArtSig(coverKey(a.ID), "cover")
	}
	return out
}

func (s *Server) appMusic(w http.ResponseWriter, r *http.Request) {
	out := []AppAlbum{}
	if mayListen(auth.UserFrom(r.Context())) {
		albums, err := s.Store.ListMusicAlbums(r.Context())
		if err != nil {
			s.internal(w, "list music", err)
			return
		}
		for i := range albums {
			out = append(out, s.appAlbum(&albums[i]))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": out})
}

func (s *Server) appMusicAlbum(w http.ResponseWriter, r *http.Request) {
	if !mayListen(auth.UserFrom(r.Context())) {
		writeError(w, http.StatusNotFound, "no such album")
		return
	}
	a := s.albumFor(w, r)
	if a == nil {
		return
	}
	tracks, err := s.Store.ListMusicTracks(r.Context(), a.ID)
	if err != nil {
		s.internal(w, "list tracks", err)
		return
	}
	out := make([]AppTrack, 0, len(tracks))
	for _, t := range tracks {
		q, _ := s.links.SignLink(auth.LinkMusic, t.ID)
		out = append(out, AppTrack{ID: t.ID, Title: t.Title, Artist: t.Artist, Disc: t.Disc, Track: t.Track, DurationSec: t.DurationSec,
			Codec: t.Codec, ContentType: musicType(t.Path), URL: "/api/v1/play/music/" + strconv.FormatInt(t.ID, 10) + "?" + q})
	}
	writeJSON(w, http.StatusOK, map[string]any{"album": s.appAlbum(a), "tracks": out})
}

func (s *Server) appMusicCover(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if !s.links.ArtValid(coverKey(id), "cover", r.URL.Query().Get("sig")) {
		writeError(w, http.StatusForbidden, "bad artwork link")
		return
	}
	s.musicCover(w, r)
}

var musicTypes = map[string]string{
	".mp3": "audio/mpeg", ".flac": "audio/flac", ".m4a": "audio/mp4", ".aac": "audio/aac",
	".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg", ".wav": "audio/wav",
	".aif": "audio/aiff", ".aiff": "audio/aiff", ".wma": "audio/x-ms-wma", ".mka": "audio/x-matroska",
}

func musicType(path string) string {
	if t, ok := musicTypes[strings.ToLower(filepath.Ext(path))]; ok {
		return t
	}
	return "application/octet-stream"
}

// playMusic serves a song with byte ranges, converted with as=flac for
// players that can't play its own format.
func (s *Server) playMusic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	u, ok := s.linkOrUser(w, r, auth.LinkMusic, id)
	if !ok {
		return
	}
	t, err := s.Store.GetMusicTrack(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || err == nil && u != nil && !mayListen(u) {
		writeError(w, http.StatusNotFound, "no such song")
		return
	}
	if err != nil {
		s.internal(w, "get track", err)
		return
	}
	// Opened inside the library folder: a stored path can't reach outside it.
	f, err := os.OpenInRoot(s.Config.LibraryDir, filepath.FromSlash(t.Path))
	if err != nil {
		writeError(w, http.StatusGone, "this song is missing from the library folder")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		writeError(w, http.StatusGone, "this song is missing from the library folder")
		return
	}
	typ := musicType(t.Path)
	switch as := r.URL.Query().Get("as"); as {
	case "":
	case "flac":
		c, err := s.asFLAC(r, t)
		if err != nil {
			if r.Context().Err() != nil {
				return // the player went away
			}
			if errors.Is(err, music.ErrNoConvert) {
				writeError(w, http.StatusNotImplemented, capitalize(err.Error())+".")
				return
			}
			s.Log.Warn("convert song", "id", t.ID, "err", err)
			writeError(w, http.StatusUnprocessableEntity, "this song can't be converted; the file may be damaged")
			return
		}
		defer c.Close()
		if st, err = c.Stat(); err != nil {
			s.internal(w, "converted song", err)
			return
		}
		f, typ = c, "audio/flac"
	default:
		writeError(w, http.StatusBadRequest, "songs can only be converted to flac")
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func (s *Server) asFLAC(r *http.Request, t *store.MusicTrack) (*os.File, error) {
	if s.Music == nil {
		return nil, music.ErrNoConvert
	}
	return s.Music.OpenAsFLAC(r.Context(), t)
}
