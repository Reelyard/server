package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/reelyard/server/internal/auth"
	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/lang"
	"github.com/reelyard/server/internal/store"
)

// Subtitles inside a video for the apps, and changing the ones saved next to it.

func (s *Server) routesSubtitles(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/files/{id}/tracks/{stream}", s.serveBuiltIn) // signed link or signed in

	mux.Handle("GET /api/v1/files/{id}/subtitles", s.authed(s.getSubtitles))
	mux.Handle("GET /api/v1/files/{id}/subtitles/offers", s.authed(s.subtitleOffers))
	mux.Handle("POST /api/v1/files/{id}/subtitles/use", s.authed(s.useSubtitle))
	mux.Handle("POST /api/v1/files/{id}/subtitles/upload", s.authed(s.uploadSubtitle))
	mux.Handle("PUT /api/v1/files/{id}/subtitles/{sub}", s.authed(s.moveSubtitle))
	mux.Handle("DELETE /api/v1/files/{id}/subtitles/{sub}", s.authed(s.deleteSubtitle))
}

// linkOrUser lets in a signed link (u is nil) or someone signed in, whose
// handler must check User.MaySee.
func (s *Server) linkOrUser(w http.ResponseWriter, r *http.Request, kind string, id int64) (u *store.User, ok bool) {
	q := r.URL.Query()
	if q.Get("sig") != "" {
		if !s.links.ValidLink(kind, id, q.Get("exp"), q.Get("sig")) {
			writeError(w, http.StatusForbidden, "this link has expired; ask for a new one")
			return nil, false
		}
		return nil, true
	}
	u, err := s.Auth.Authenticate(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "sign in required")
		return nil, false
	}
	return u, true
}

// ---- subtitles inside the video ----

// builtInLinks lists the subtitles inside a video that apps can show.
func (s *Server) builtInLinks(mf *store.MediaFile) []PlaySubtitle {
	out := []PlaySubtitle{}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return out
	}
	q, _ := s.links.SignLink(auth.LinkTracks, mf.ID)
	same := map[string]int{} // tracks shown, by name
	for _, t := range mf.SubTracks {
		if t.Text {
			same[importer.TrackName(t)]++
		}
	}
	nth := map[string]int{}
	for _, t := range mf.SubTracks {
		if !t.Text {
			continue
		}
		name := importer.TrackName(t)
		if same[name] > 1 {
			nth[name]++
			switch {
			case t.Title != "" && t.Title != name:
				name += " · " + t.Title
			case nth[name] > 1:
				name += " " + strconv.Itoa(nth[name])
			}
		}
		if slices.ContainsFunc(mf.Subtitles, func(f store.SubtitleFile) bool { return lang.Name(f.Lang) == name }) {
			name += " (in the video)"
		}
		// Ids of saved subtitles are positive.
		out = append(out, PlaySubtitle{ID: -int64(t.Stream) - 1, Lang: t.Lang, Name: name, BuiltIn: true,
			URL: "/api/v1/files/" + strconv.FormatInt(mf.ID, 10) + "/tracks/" + strconv.Itoa(t.Stream) + "?" + q})
	}
	return out
}

const (
	extractWait = 15 * time.Second // before answering "not ready yet"
	extractMax  = time.Hour
	extractKeep = 90 * 24 * time.Hour // since they were last extracted
)

// extracts are the videos whose subtitles are being read out. That takes as
// long as reading the whole video, so requests share it and may leave.
type extracts struct {
	mu   sync.Mutex
	jobs map[string]*extractJob
	turn chan struct{}
}

type extractJob struct {
	done chan struct{}
	err  error
}

// extract returns the folder with a video's subtitles, and the job filling
// it when it isn't there yet.
func (s *Server) extract(mf *store.MediaFile, tracks []store.SubTrack) (string, *extractJob, error) {
	src := s.libraryPath(mf)
	fi, err := os.Stat(src)
	if err != nil {
		return "", nil, err
	}
	parent := filepath.Join(s.Config.DataDir, "cache", "subtitles")
	// A replaced video has another size or time, so it is read again.
	name := strconv.FormatInt(mf.ID, 10) + "-" + strconv.FormatInt(fi.Size(), 36) + "-" + strconv.FormatInt(fi.ModTime().Unix(), 36)
	dir := filepath.Join(parent, name)
	x := &s.extracts
	x.mu.Lock()
	defer x.mu.Unlock()
	if j := x.jobs[name]; j != nil {
		return dir, j, nil
	}
	if _, err := os.Stat(dir); err == nil {
		return dir, nil, nil
	}
	if x.jobs == nil {
		x.jobs, x.turn = map[string]*extractJob{}, make(chan struct{}, 1)
	}
	j := &extractJob{done: make(chan struct{})}
	x.jobs[name] = j
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), extractMax)
		defer cancel()
		go func() {
			select {
			case <-s.closing:
				cancel()
			case <-ctx.Done():
			}
		}()
		x.turn <- struct{}{} // one at a time: it is all disk reading
		pruneExtracts(parent)
		j.err = importer.ExtractSubtitles(ctx, src, dir, tracks)
		<-x.turn
		if j.err != nil {
			s.Log.Warn("read built-in subtitles", "file", mf.ID, "err", j.err)
			close(j.done)
			time.Sleep(time.Minute) // whoever asks again meanwhile hears why, instead of starting over
		}
		x.mu.Lock()
		delete(x.jobs, name)
		x.mu.Unlock()
		if j.err == nil {
			close(j.done)
		}
	}()
	return dir, j, nil
}

func pruneExtracts(parent string) {
	entries, _ := os.ReadDir(parent)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > extractKeep {
			_ = os.RemoveAll(filepath.Join(parent, e.Name()))
		}
	}
}

// serveBuiltIn serves a subtitle from inside a video as WebVTT, or 202 while
// it is being read out.
func (s *Server) serveBuiltIn(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	u, ok := s.linkOrUser(w, r, auth.LinkTracks, id)
	if !ok {
		return
	}
	mf, err := s.Store.GetMediaFile(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internal(w, "get media file", err)
		return
	}
	if err != nil || (u != nil && !u.MaySee(mf.TitleID)) {
		writeError(w, http.StatusNotFound, "no such library file")
		return
	}
	s.probeIfNeeded(r.Context(), mf)
	var text []store.SubTrack
	for _, t := range mf.SubTracks {
		if t.Text {
			text = append(text, t)
		}
	}
	stream, _ := strconv.Atoi(r.PathValue("stream"))
	if !slices.ContainsFunc(text, func(t store.SubTrack) bool { return strconv.Itoa(t.Stream) == r.PathValue("stream") }) {
		writeError(w, http.StatusNotFound, "this video has no such text subtitle")
		return
	}
	dir, job, err := s.extract(mf, text)
	if err != nil {
		writeError(w, http.StatusGone, "this file is missing from the library folder")
		return
	}
	if job != nil {
		select {
		case <-job.done:
		case <-r.Context().Done():
			return
		case <-time.After(extractWait):
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusAccepted, map[string]any{"status": "preparing"})
			return
		}
		if job.err != nil {
			writeError(w, http.StatusUnprocessableEntity, "the subtitles in this video can't be read")
			return
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(stream)+".srt"))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "this subtitle can't be read from the video")
		return
	}
	vtt := []byte("WEBVTT\n\n")
	if len(bytes.TrimSpace(b)) > 0 { // some tracks have no lines at all
		if vtt, err = importer.ToVTT(b); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "this subtitle can't be read from the video")
			return
		}
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(vtt)
}

// ---- saved subtitles ----

func (s *Server) mediaFile(w http.ResponseWriter, r *http.Request) (*store.MediaFile, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, false
	}
	mf, err := s.Store.GetMediaFile(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such library file")
		return nil, false
	}
	if err != nil {
		s.internal(w, "get media file", err)
		return nil, false
	}
	return mf, true
}

// savedSubtitle finds the subtitle named in the path among the file's own.
func (s *Server) savedSubtitle(w http.ResponseWriter, r *http.Request) (*store.MediaFile, *store.SubtitleFile, bool) {
	mf, ok := s.mediaFile(w, r)
	if !ok {
		return nil, nil, false
	}
	for i := range mf.Subtitles {
		if strconv.FormatInt(mf.Subtitles[i].ID, 10) == r.PathValue("sub") {
			return mf, &mf.Subtitles[i], true
		}
	}
	writeError(w, http.StatusNotFound, "no such subtitle")
	return nil, nil, false
}

// writeSubtitles answers with the file as it is now, and, after a change,
// the first line of that language's subtitle to check the timing by.
func (s *Server) writeSubtitles(w http.ResponseWriter, r *http.Request, id int64, changed string) {
	mf, err := s.Store.GetMediaFile(r.Context(), id)
	if err != nil {
		s.internal(w, "get media file", err)
		return
	}
	out := map[string]any{"file": mf}
	for _, f := range mf.Subtitles {
		if f.Lang != changed {
			continue
		}
		if b, err := importer.ReadSubtitle(s.Config.LibraryDir, f.Path); err == nil {
			if at, text := importer.FirstLine(b); text != "" {
				out["firstLine"] = map[string]any{"at": at, "text": text}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getSubtitles(w http.ResponseWriter, r *http.Request) {
	mf, ok := s.mediaFile(w, r)
	if !ok {
		return
	}
	s.probeIfNeeded(r.Context(), mf)
	writeJSON(w, http.StatusOK, map[string]any{"file": mf})
}

func (s *Server) subtitleOffers(w http.ResponseWriter, r *http.Request) {
	mf, ok := s.mediaFile(w, r)
	if !ok {
		return
	}
	l := lang.Normalize(r.URL.Query().Get("lang"))
	if l == "" {
		writeError(w, http.StatusBadRequest, "choose a language")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	offers, err := s.Importer.Offers(ctx, mf.ID, l)
	if err != nil {
		s.internal(w, "search subtitles", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"offers": offers})
}

func (s *Server) useSubtitle(w http.ResponseWriter, r *http.Request) {
	mf, ok := s.mediaFile(w, r)
	if !ok {
		return
	}
	var body struct {
		Key  string `json:"key"`
		Lang string `json:"lang"`
	}
	if !decode(w, r, &body) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	if err := s.Importer.UseOffer(ctx, mf.ID, body.Key); err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, importer.ErrNoOffer) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	s.writeSubtitles(w, r, mf.ID, lang.Normalize(body.Lang))
}

func (s *Server) uploadSubtitle(w http.ResponseWriter, r *http.Request) {
	mf, ok := s.mediaFile(w, r)
	if !ok {
		return
	}
	l := lang.Normalize(r.URL.Query().Get("lang"))
	if l == "" {
		writeError(w, http.StatusBadRequest, "choose a language")
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "subtitles can be at most 5 MB")
		return
	}
	srt, err := importer.ToSRT(b)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "this isn't an SRT or WebVTT subtitle")
		return
	}
	if err := importer.SaveSubtitle(r.Context(), s.Store, s.Config.LibraryDir, mf, l, srt, importer.SourceUpload, ""); err != nil {
		s.internal(w, "save subtitle", err)
		return
	}
	s.writeSubtitles(w, r, mf.ID, l)
}

func (s *Server) moveSubtitle(w http.ResponseWriter, r *http.Request) {
	mf, sf, ok := s.savedSubtitle(w, r)
	if !ok {
		return
	}
	var body struct {
		ShiftMs *int `json:"shiftMs"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.ShiftMs == nil || *body.ShiftMs < -3600_000 || *body.ShiftMs > 3600_000 {
		writeError(w, http.StatusBadRequest, "shiftMs must be within an hour")
		return
	}
	if err := importer.MoveSubtitle(r.Context(), s.Store, s.Config.LibraryDir, sf, *body.ShiftMs); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusGone, "this subtitle is missing from the library folder")
			return
		}
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.writeSubtitles(w, r, mf.ID, sf.Lang)
}

func (s *Server) deleteSubtitle(w http.ResponseWriter, r *http.Request) {
	mf, sf, ok := s.savedSubtitle(w, r)
	if !ok {
		return
	}
	if err := importer.DeleteSubtitle(r.Context(), s.Store, s.Config.LibraryDir, sf); err != nil {
		s.internal(w, "delete subtitle", err)
		return
	}
	s.writeSubtitles(w, r, mf.ID, "")
}
