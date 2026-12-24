package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/reelyard/server/internal/engine"
	"github.com/reelyard/server/internal/lang"
	"github.com/reelyard/server/internal/profile"
	"github.com/reelyard/server/internal/search"
	"github.com/reelyard/server/internal/store"
	"github.com/reelyard/server/internal/stremio"
)

// Replacing library files that lack audio in a wanted language: first look
// for releases that have it, then download the ones the user picks. The
// importer puts each in place of the old file once it has checked it.

func (s *Server) routesReplace(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/library/check/releases", s.authed(s.findReleases))
	mux.Handle("DELETE /api/v1/library/check/releases", s.authed(s.stopFindReleases))
	mux.Handle("POST /api/v1/library/check/replace", s.authed(s.startReplacements))
	mux.Handle("DELETE /api/v1/files/{id}/replacement", s.authed(s.cancelReplacement))
}

// releaseRun is the current or last search for releases.
type releaseRun struct {
	Running bool   `json:"running"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Title   string `json:"title,omitempty"`
	Error   string `json:"error,omitempty"`
	Stopped bool   `json:"stopped,omitempty"`
	found   map[int64]foundRelease
	stop    context.CancelFunc
}

// foundRelease is the best release for a file, or why there is none.
type foundRelease struct {
	lang string
	cand *search.Candidate
	note string
}

type releaseView struct {
	Name       string `json:"name"`
	Size       int64  `json:"size,omitempty"`
	Pack       bool   `json:"pack,omitempty"` // Size may be the whole season's
	Seeders    int    `json:"seeders"`        // -1: not known
	Resolution string `json:"resolution,omitempty"`
	// Lower: its picture is smaller than the file's.
	Lower bool `json:"lower,omitempty"`
}

func (f foundRelease) view(mf *store.MediaFile) *releaseView {
	if f.cand == nil {
		return nil
	}
	st := f.cand.Stream
	was, is := slices.Index(profile.Resolutions, mf.Resolution), slices.Index(profile.Resolutions, st.Info.Resolution)
	return &releaseView{Name: st.TorrentName, Size: st.Size, Pack: st.Info.SeasonPack, Seeders: st.Seeders, Resolution: st.Info.Resolution,
		Lower: was >= 0 && is > was}
}

// releasePause is left between searches, to go easy on the suppliers.
var releasePause = time.Second

func (s *Server) findReleases(w http.ResponseWriter, r *http.Request) {
	ids, ok := checkIDs(w, r)
	if !ok {
		return
	}
	if sups, err := s.Suppliers.Enabled(r.Context(), stremio.ResStream); err != nil || len(sups) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "add a supplier that gives streams first")
		return
	}
	other := lang.Normalize(r.URL.Query().Get("audio"))
	c := &s.check
	c.mu.Lock()
	if c.releases.Running {
		c.mu.Unlock()
		writeError(w, http.StatusConflict, "Reelyard is already looking for releases")
		return
	}
	ctx, stop := s.background()
	found := c.releases.found
	if found == nil {
		found = map[int64]foundRelease{}
	}
	c.releases = releaseRun{Running: true, Total: len(ids), found: found, stop: stop}
	c.mu.Unlock()
	go s.runReleases(ctx, stop, ids, other)
	s.writeCheck(w, r, http.StatusAccepted)
}

func (s *Server) runReleases(ctx context.Context, stop func(), ids []int64, other string) {
	defer stop()
	c := &s.check
	packs := map[string]map[string]bool{} // season → releases picked for its episodes
	silent := 0
	for i, id := range ids {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(releasePause):
			}
		}
		if ctx.Err() != nil {
			break
		}
		mf, err := s.Store.GetMediaFile(ctx, id)
		if err != nil {
			continue
		}
		c.mu.Lock()
		c.releases.Title = mf.TitleName
		c.mu.Unlock()
		season := mf.TitleID
		if i := strings.LastIndexByte(season, ':'); i > 0 {
			season = season[:i]
		}
		f, answered := s.findRelease(ctx, mf, other, packs[season])
		if ctx.Err() != nil {
			break
		}
		if f.cand != nil {
			if packs[season] == nil {
				packs[season] = map[string]bool{}
			}
			packs[season][strings.ToLower(f.cand.InfoHash)] = true
		}
		c.mu.Lock()
		c.releases.Done++
		c.releases.found[id] = f
		c.mu.Unlock()
		if answered {
			silent = 0
		} else if silent++; silent == subtitleGiveUp && i < len(ids)-1 {
			c.mu.Lock()
			c.releases.Error = "Your suppliers stopped answering, so Reelyard stopped asking. Try again later."
			c.mu.Unlock()
			break
		}
	}
	c.mu.Lock()
	c.releases.Running, c.releases.Title, c.releases.Stopped = false, "", ctx.Err() != nil
	c.mu.Unlock()
}

// findRelease picks the best release with the language a file lacks.
// answered is false when no supplier did.
func (s *Server) findRelease(ctx context.Context, mf *store.MediaFile, other string, siblings map[string]bool) (f foundRelease, answered bool) {
	prefs := s.audioPrefs(ctx, mf.TitleID, other)
	if len(prefs) == 0 {
		return foundRelease{note: "no audio language is chosen for this title"}, true
	}
	f.lang = prefs[0]
	fail := func(what string, err error) (foundRelease, bool) {
		s.Log.Warn(what, "media", mf.ID, "err", err)
		f.note = "the search failed"
		return f, false
	}
	_, season, episode, err := search.ParseID(mf.TitleType, mf.TitleID)
	if err != nil {
		f.note = "this title can't be looked up"
		return f, true
	}
	prof, err := s.replaceProfile(ctx, mf, f.lang)
	if err != nil {
		return fail("read profile", err)
	}
	blocked, err := s.Store.BlockedFor(ctx, mf.TitleID)
	if err != nil {
		return fail("read blocklist", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := s.altSearch(ctx, mf.TitleType, mf.TitleID)
	if err != nil {
		return fail("find releases", err)
	}
	answered = slices.ContainsFunc(res.Suppliers, func(r search.SupplierResult) bool { return r.Error == "" })
	if !answered {
		f.note = "no supplier answered"
		return f, false
	}
	cx := profile.Context{Episode: mf.TitleType == "series", Season: season, Number: episode, Blocked: blocked, Siblings: siblings}
	ranked := profile.Rank(prof, res.Candidates, cx)
	for _, r := range ranked {
		if !r.Eval.Accepted || len(r.Problems) > 0 || r.Stream.Seeders == 0 {
			continue
		}
		if _, have := s.Engine.Find(r.InfoHash, fileIdx(r.Candidate)); have {
			continue
		}
		c := r.Candidate
		f.cand = &c
		return f, true
	}
	f.note = "no release with " + lang.Name(f.lang) + " audio found"
	if len(res.Candidates) > 0 {
		f.note += " that fits (" + profile.Summary(ranked) + ")"
	}
	if len(ranked) > 0 && ranked[0].Eval.Accepted {
		f.note = "the releases with " + lang.Name(f.lang) + " audio are already in your downloads, or nobody shares them"
	}
	return f, true
}

func fileIdx(c search.Candidate) int {
	if c.FileIdx != nil {
		return *c.FileIdx
	}
	return -1
}

// replaceProfile is the title's quality profile, but insisting on the
// language. Untracked titles get one that prefers the picture they have.
func (s *Server) replaceProfile(ctx context.Context, mf *store.MediaFile, l string) (*store.Profile, error) {
	p := &store.Profile{BlockedTerms: profile.DefaultBlocked, MinSeeders: 1}
	it, err := s.Store.ItemByItemID(ctx, mf.TitleID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// The same, then better, then worse.
		at := max(0, slices.Index(profile.Resolutions, mf.Resolution))
		p.Resolutions = append(p.Resolutions, profile.Resolutions[at])
		for i := at - 1; i >= 0; i-- {
			p.Resolutions = append(p.Resolutions, profile.Resolutions[i])
		}
		p.Resolutions = append(p.Resolutions, profile.Resolutions[at+1:]...)
	case err != nil:
		return nil, err
	default:
		ti, err := s.Store.GetTitle(ctx, it.TitleID)
		if err != nil {
			return nil, err
		}
		if p, err = s.Store.GetProfile(ctx, ti.ProfileID); err != nil {
			return nil, err
		}
	}
	p.AudioLangs, p.AudioRequired = []string{l}, true
	return p, nil
}

func (s *Server) stopFindReleases(w http.ResponseWriter, r *http.Request) {
	c := &s.check
	c.mu.Lock()
	if c.releases.Running {
		c.releases.stop()
	}
	c.mu.Unlock()
	s.settle(func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.releases.Running
	})
	s.writeCheck(w, r, http.StatusOK)
}

// startReplacements downloads the releases found for these files.
func (s *Server) startReplacements(w http.ResponseWriter, r *http.Request) {
	ids, ok := checkIDs(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	type job struct {
		mf *store.MediaFile
		f  foundRelease
	}
	var jobs []job
	var need int64
	for _, id := range ids {
		s.check.mu.Lock()
		f := s.check.releases.found[id]
		s.check.mu.Unlock()
		mf, err := s.Store.GetMediaFile(ctx, id)
		if errors.Is(err, store.ErrNotFound) || f.cand == nil {
			continue
		}
		if err != nil {
			s.internal(w, "get media file", err)
			return
		}
		if rep, err := s.Store.Replacement(ctx, id); err == nil && rep.State != store.ReplaceFailed {
			continue
		}
		jobs = append(jobs, job{mf, f})
		if !f.cand.Stream.Info.SeasonPack { // only its one file is fetched, of unknown size
			need += f.cand.Stream.Size
		}
	}
	if len(jobs) == 0 {
		writeError(w, http.StatusConflict, "These releases aren't on offer any more. Look for releases again.")
		return
	}
	if err := s.Engine.RoomFor(need); err != nil {
		writeError(w, http.StatusInsufficientStorage, fmt.Sprintf("These don't all fit: %s. Choose fewer.", err))
		return
	}
	for _, j := range jobs {
		note, err := s.startReplacement(ctx, j.mf, j.f)
		if err != nil {
			s.downloadErr(w, "start replacement", err)
			return
		}
		s.check.mu.Lock()
		if note == "" {
			delete(s.check.releases.found, j.mf.ID)
		} else {
			s.check.releases.found[j.mf.ID] = foundRelease{lang: j.f.lang, note: note}
		}
		s.check.mu.Unlock()
	}
	s.writeCheck(w, r, http.StatusAccepted)
}

func (s *Server) startReplacement(ctx context.Context, mf *store.MediaFile, f foundRelease) (note string, err error) {
	ctx = context.WithoutCancel(ctx) // both or neither
	c := f.cand
	var seeders *int
	if c.Stream.Seeders >= 0 {
		seeders = &c.Stream.Seeders
	}
	d, err := s.Engine.Add(ctx, engine.AddRequest{InfoHash: c.InfoHash, FileIdx: c.FileIdx, Sources: c.Sources, Name: c.Stream.TorrentName,
		TitleType: mf.TitleType, TitleID: mf.TitleID, TitleName: mf.TitleName, Seeders: seeders})
	if errors.Is(err, engine.ErrDuplicate) {
		return "this release is already in your downloads", nil
	}
	if err != nil {
		return "", err
	}
	// A failed one's download, if it still has any, makes way.
	if was, err := s.Store.Replacement(ctx, mf.ID); err == nil && was.DownloadID != nil {
		_ = s.Engine.Remove(ctx, *was.DownloadID, true)
	}
	if err := s.Store.StartReplacement(ctx, store.Replacement{MediaFileID: mf.ID, DownloadID: &d.ID, Lang: f.lang,
		InfoHash: strings.ToLower(c.InfoHash), FileIdx: fileIdx(*c), Name: c.Stream.TorrentName}); err != nil {
		_ = s.Engine.Remove(ctx, d.ID, true)
		if errors.Is(err, store.ErrDuplicate) {
			return "this file is already being replaced", nil
		}
		return "", err
	}
	return "", nil
}

// replacements describes the ones under way or failed, by media file.
func (s *Server) replacements(ctx context.Context, downloads []store.Download) (map[int64]map[string]any, error) {
	reps, err := s.Store.ListReplacements(ctx)
	if err != nil {
		return nil, err
	}
	state := map[int64]store.Download{}
	for _, d := range downloads {
		state[d.ID] = d
	}
	out := map[int64]map[string]any{}
	for _, r := range reps {
		v := map[string]any{"state": r.State, "name": r.Name, "lang": r.Lang}
		if r.Error != "" {
			v["error"] = r.Error
		}
		if r.DownloadID != nil && r.State == store.ReplaceDownloading {
			d := state[*r.DownloadID]
			if s.Engine != nil {
				if live, err := s.Engine.Get(*r.DownloadID); err == nil {
					d = live.Download
				}
			}
			if d.State == store.StateQueued || d.State == store.StatePaused {
				v["state"] = d.State
			}
			if d.Size > 0 {
				v["percent"] = d.DoneBytes * 100 / d.Size
			}
		}
		out[r.MediaFileID] = v
	}
	return out, nil
}

// cancelReplacement stops one and deletes what it downloaded, or dismisses
// a failed one. The library file is left as it is.
func (s *Server) cancelReplacement(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	rep, err := s.Store.Replacement(r.Context(), id)
	if err == nil {
		if err = s.Store.CancelReplacement(r.Context(), id); errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusConflict, "The new file is being put in place right now, so it can't be cancelled any more.")
			return
		}
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internal(w, "cancel replacement", err)
		return
	}
	if rep != nil && rep.DownloadID != nil {
		if err := s.Engine.Remove(context.WithoutCancel(r.Context()), *rep.DownloadID, true); err != nil && !errors.Is(err, engine.ErrNotFound) {
			s.internal(w, "remove replacement download", err)
			return
		}
	}
	s.writeCheck(w, r, http.StatusOK)
}
