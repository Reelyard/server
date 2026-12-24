package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/lang"
	"github.com/reelyard/server/internal/store"
)

// The library check: which files lack subtitles or audio in the wanted
// languages, and fixing many of them in one go.

func (s *Server) routesCheck(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/library/check", s.authed(s.getCheck))
	mux.Handle("POST /api/v1/library/check", s.authed(s.startCheck))
	mux.Handle("POST /api/v1/library/check/subtitles", s.authed(s.checkSubtitles))
	mux.Handle("DELETE /api/v1/library/check/subtitles", s.authed(s.stopCheckSubtitles))
	mux.Handle("POST /api/v1/library/check/match", s.authed(s.startMatch))
	mux.Handle("DELETE /api/v1/library/check/match", s.authed(s.stopMatch))
	mux.Handle("POST /api/v1/library/check/match/repair", s.authed(s.repairMatch))
	mux.Handle("POST /api/v1/library/check/audio", s.authed(s.checkAudio))
	mux.Handle("DELETE /api/v1/library/check/audio", s.authed(s.stopCheckAudio))
}

// libraryCheck keeps what was seen in each file, so that only changed ones
// are read again. Which languages are wanted is looked up on every request.
type libraryCheck struct {
	mu          sync.Mutex
	scanning    bool
	done, total int
	seen        map[int64]seenFile
	subs        subtitleRun
	releases    releaseRun
	match       matchRun
}

type seenFile struct {
	info     *importer.AudioInfo // nil when the file is gone
	imported time.Time           // another time means it was replaced since
}

// subtitleRun is the current or last search for many files' subtitles.
type subtitleRun struct {
	Running bool             `json:"running"`
	Done    int              `json:"done"`
	Total   int              `json:"total"`
	Saved   int              `json:"saved"`  // files that got at least one
	None    int              `json:"none"`   // files nobody had anything for
	Failed  int              `json:"failed"` // files whose supplier or download failed
	Title   string           `json:"title,omitempty"`
	Error   string           `json:"error,omitempty"` // why it ended early
	Stopped bool             `json:"stopped,omitempty"`
	last    map[int64]string // each file's outcome, when it got none
	stop    context.CancelFunc
}

const (
	checkWorkers = 3 // files looked at together: each is a short read
	// subtitleGiveUp files in a row without an answer end a run: the
	// supplier is down, or has had enough of us.
	subtitleGiveUp = 5
)

// subtitlePause is left between files, to go easy on the suppliers.
var subtitlePause = time.Second

// background is a context that ends when the server stops.
func (s *Server) background() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-s.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// look reads one file's tracks, unless it is as it was the last time.
func (c *libraryCheck) look(ctx context.Context, s *Server, id int64) {
	mf, err := s.Store.GetMediaFile(ctx, id)
	if err != nil {
		return
	}
	c.mu.Lock()
	old := c.seen[id].info
	c.mu.Unlock()
	info, err := old, error(nil)
	if old == nil || old.Problem != "" || !old.Current(s.libraryPath(mf)) {
		info, err = importer.ReadAudio(ctx, s.libraryPath(mf))
		if err == nil {
			if perr := importer.EnsureProbe(ctx, s.Store, s.Config.LibraryDir, mf); perr != nil {
				s.Log.Debug("check file", "media", id, "err", perr)
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		info = nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[int64]seenFile{}
	}
	c.seen[id] = seenFile{info, mf.ImportedAt}
}

// startCheck looks at every file, in the background.
func (s *Server) startCheck(w http.ResponseWriter, r *http.Request) {
	files, err := s.Store.ListMediaFiles(r.Context(), "")
	if err != nil {
		s.internal(w, "list library", err)
		return
	}
	c := &s.check
	c.mu.Lock()
	start := !c.scanning
	if start {
		c.scanning, c.done, c.total = true, 0, len(files)
	}
	c.mu.Unlock()
	if start {
		go func() {
			ctx, cancel := s.background()
			defer cancel()
			ids := make(chan int64)
			var wg sync.WaitGroup
			for range checkWorkers {
				wg.Go(func() {
					for id := range ids {
						c.look(ctx, s, id)
						c.mu.Lock()
						c.done++
						c.mu.Unlock()
					}
				})
			}
			for _, f := range files {
				if ctx.Err() != nil {
					break
				}
				ids <- f.ID
			}
			close(ids)
			wg.Wait()
			c.mu.Lock()
			c.scanning = false
			c.mu.Unlock()
		}()
	}
	s.writeCheck(w, r, http.StatusAccepted)
}

// checkRow is a file with something to say about it.
type checkRow struct {
	ID        int64  `json:"id"`
	TitleType string `json:"titleType"`
	TitleID   string `json:"titleId"`
	TitleName string `json:"titleName"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	// Subtitles are the wanted languages it has none in.
	Subtitles []string `json:"subtitles"`
	// LastSearch is how the last search for them ended: none or failed.
	LastSearch string `json:"lastSearch,omitempty"`
	// Audio is the languages it has.
	Audio []string `json:"audio"`
	// PlayFirst is a wanted language it has that doesn't play first.
	PlayFirst string `json:"playFirst,omitempty"`
	// NoAudio is the most wanted language, when it isn't in the file;
	// Unsure when a track that doesn't name its language could be it.
	NoAudio string `json:"noAudio,omitempty"`
	Unsure  bool   `json:"unsure,omitempty"`
	// Shared: its download is kept for sharing, so a new copy takes extra room.
	Shared     bool   `json:"shared,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	// Release is what could replace a file without the language, or
	// ReleaseNote why nothing can, once that was looked for.
	Release     *releaseView   `json:"release,omitempty"`
	ReleaseNote string         `json:"releaseNote,omitempty"`
	Replace     map[string]any `json:"replace,omitempty"`
	Problem     string         `json:"problem,omitempty"`
	Job         map[string]any `json:"job,omitempty"`
}

// audioPrefs are the audio languages for a title, preferred first; other is
// used for titles that don't have any set.
func (s *Server) audioPrefs(ctx context.Context, titleID, other string) []string {
	if l := s.Importer.AudioLangs(ctx, titleID); len(l) > 0 {
		return l
	}
	if other != "" {
		return []string{other}
	}
	return nil
}

func (s *Server) writeCheck(w http.ResponseWriter, r *http.Request, status int) {
	ctx := r.Context()
	other := lang.Normalize(r.URL.Query().Get("audio"))
	files, err := s.Store.ListMediaFiles(ctx, "")
	if err != nil {
		s.internal(w, "list library", err)
		return
	}
	downloads, err := s.Store.ListDownloads(ctx)
	if err != nil {
		s.internal(w, "list downloads", err)
		return
	}
	kept := map[int64]bool{}
	for _, d := range downloads {
		kept[d.ID] = !d.DataRemoved
	}
	jobs := map[int64]map[string]any{}
	s.audioJobs.mu.Lock()
	for id, j := range s.audioJobs.jobs {
		jobs[id] = j.view()
	}
	s.audioJobs.mu.Unlock()
	reps, err := s.replacements(ctx, downloads)
	if err != nil {
		s.internal(w, "list replacements", err)
		return
	}
	c := &s.check
	for _, mf := range files {
		c.mu.Lock()
		f, looked := c.seen[mf.ID]
		c.mu.Unlock()
		if looked && !f.imported.Equal(mf.ImportedAt) {
			c.look(ctx, s, mf.ID)
		}
	}
	c.mu.Lock()
	scan := map[string]any{"running": c.scanning, "done": c.done, "total": c.total}
	subs := c.subs
	seen := make(map[int64]seenFile, len(c.seen))
	for id, f := range c.seen {
		seen[id] = f
	}
	releases, match := c.releases, c.match
	found := make(map[int64]foundRelease, len(releases.found))
	for id, f := range releases.found {
		found[id] = f
	}
	last := make(map[int64]string, len(subs.last))
	for id, v := range subs.last {
		last[id] = v
	}
	c.mu.Unlock()

	rows, noLang := []checkRow{}, 0
	for _, mf := range files {
		f, looked := seen[mf.ID]
		if !looked {
			continue
		}
		info := f.info
		row := checkRow{ID: mf.ID, TitleType: mf.TitleType, TitleID: mf.TitleID, TitleName: mf.TitleName, Path: mf.Path, Size: mf.Size, Resolution: mf.Resolution, Replace: reps[mf.ID],
			Subtitles: []string{}, Audio: []string{}, Job: jobs[mf.ID]}
		if info == nil {
			row.Problem = "This file is missing from the library folder."
			rows = append(rows, row)
			continue
		}
		row.Subtitles = s.Importer.MissingSubtitles(ctx, mf)
		if len(row.Subtitles) > 0 {
			row.LastSearch = last[mf.ID]
		}
		for _, t := range info.Tracks {
			if !slices.Contains(row.Audio, t.Lang) {
				row.Audio = append(row.Audio, t.Lang)
			}
		}
		prefs := s.audioPrefs(ctx, mf.TitleID, other)
		if len(prefs) == 0 {
			noLang++
		}
		if len(prefs) > 0 && len(info.Tracks) > 0 {
			if keep := info.First(prefs); keep != nil {
				row.PlayFirst = info.Tracks[keep[0]].Lang
				row.Shared = mf.Method == importer.MethodHardlink && mf.DownloadID != nil && kept[*mf.DownloadID]
			}
			if has, sure := info.Has(prefs[0]); !has {
				row.NoAudio, row.Unsure = prefs[0], !sure
				if f, ok := found[mf.ID]; ok && f.lang == prefs[0] && row.Replace == nil {
					row.Release, row.ReleaseNote = f.view(mf), f.note
				}
			}
		}
		if len(info.Tracks) == 0 || row.PlayFirst != "" {
			row.Problem = info.Problem
		}
		if len(row.Subtitles) > 0 || row.PlayFirst != "" || row.NoAudio != "" || row.Problem != "" || row.Job != nil || row.Replace != nil {
			rows = append(rows, row)
		}
	}
	writeJSON(w, status, map[string]any{
		"scan": scan, "files": len(files), "rows": rows, "subtitles": subs, "releases": releases, "match": match.view(),
		"canSearch": s.Importer.HasSubtitleSupplier(ctx), "noAudioLang": noLang,
	})
}

func (s *Server) getCheck(w http.ResponseWriter, r *http.Request) {
	s.writeCheck(w, r, http.StatusOK)
}

// checkIDs reads the files a fix is meant for.
func checkIDs(w http.ResponseWriter, r *http.Request) ([]int64, bool) {
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if !decode(w, r, &body) {
		return nil, false
	}
	if len(body.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "choose at least one file")
		return nil, false
	}
	slices.Sort(body.IDs)
	return slices.Compact(body.IDs), true
}

// checkSubtitles looks for the missing subtitles of many files, one by one.
func (s *Server) checkSubtitles(w http.ResponseWriter, r *http.Request) {
	ids, ok := checkIDs(w, r)
	if !ok {
		return
	}
	if !s.Importer.HasSubtitleSupplier(r.Context()) {
		writeError(w, http.StatusUnprocessableEntity, "add a supplier that gives subtitles first")
		return
	}
	c := &s.check
	c.mu.Lock()
	if c.subs.Running {
		c.mu.Unlock()
		writeError(w, http.StatusConflict, "Reelyard is already looking for subtitles")
		return
	}
	ctx, stop := s.background()
	last := c.subs.last
	if last == nil {
		last = map[int64]string{}
	}
	// The ones that came up empty before go last, so that a search that
	// ends early gets further the next time.
	slices.SortStableFunc(ids, func(a, b int64) int { return cmp.Compare(min(1, len(last[a])), min(1, len(last[b]))) })
	c.subs = subtitleRun{Running: true, Total: len(ids), last: last, stop: stop}
	c.mu.Unlock()
	go s.runSubtitles(ctx, ids)
	s.writeCheck(w, r, http.StatusAccepted)
}

func (s *Server) runSubtitles(ctx context.Context, ids []int64) {
	c := &s.check
	defer c.subs.stop()
	inRow := 0
	for i, id := range ids {
		if i > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(subtitlePause):
			}
		}
		if ctx.Err() != nil {
			break
		}
		outcome := s.findSubtitles(ctx, id)
		if ctx.Err() != nil && outcome == "failed" {
			break // stopped halfway: not the supplier's fault
		}
		c.mu.Lock()
		c.subs.Done++
		delete(c.subs.last, id)
		switch outcome {
		case "saved":
			c.subs.Saved++
		case "none":
			c.subs.None++
			c.subs.last[id] = outcome
		case "failed":
			c.subs.Failed++
			c.subs.last[id] = outcome
		}
		c.mu.Unlock()
		if outcome != "failed" {
			inRow = 0
		} else if inRow++; inRow == subtitleGiveUp && i < len(ids)-1 {
			c.mu.Lock()
			c.subs.Error = "Your subtitle suppliers stopped answering, so Reelyard stopped asking. Try again later."
			c.mu.Unlock()
			break
		}
	}
	c.mu.Lock()
	c.subs.Running, c.subs.Title, c.subs.Stopped = false, "", ctx.Err() != nil
	run := c.subs
	c.mu.Unlock()
	if run.Done == 0 {
		return
	}
	level, msg := "info", fmt.Sprintf("Looked for missing subtitles in %d of %d files: found some for %d", run.Done, run.Total, run.Saved)
	if run.None > 0 {
		msg += fmt.Sprintf(", none for %d", run.None)
	}
	if run.Failed > 0 {
		level, msg = "warn", msg+fmt.Sprintf(", couldn't get them for %d", run.Failed)
	}
	s.activity(level, "", msg)
}

// findSubtitles returns saved, none, failed, or "" when nothing was missing.
func (s *Server) findSubtitles(ctx context.Context, id int64) string {
	mf, err := s.Store.GetMediaFile(ctx, id)
	if err != nil {
		return ""
	}
	if _, err := os.Stat(s.libraryPath(mf)); err != nil {
		return ""
	}
	s.check.mu.Lock()
	s.check.subs.Title = mf.TitleName
	s.check.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, extractMax) // it may have to read the whole video to compare them
	defer cancel()
	res, err := s.Importer.SubtitlesQuietly(ctx, id)
	if err != nil {
		s.Log.Warn("find subtitles", "media", id, "err", err)
		return "failed"
	}
	has := func(status string) bool {
		return slices.ContainsFunc(res, func(r importer.SubtitleResult) bool { return r.Status == status })
	}
	for _, status := range []string{"saved", "failed", "none"} {
		if has(status) {
			return status
		}
	}
	return ""
}

func (s *Server) stopCheckSubtitles(w http.ResponseWriter, r *http.Request) {
	c := &s.check
	c.mu.Lock()
	if c.subs.Running {
		c.subs.stop()
	}
	c.mu.Unlock()
	s.settle(func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.subs.Running
	})
	s.writeCheck(w, r, http.StatusOK)
}

// settle waits a moment for something to stop, so the answer shows it.
func (s *Server) settle(done func() bool) {
	for i := 0; i < 50 && !done(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
}

// checkAudio makes the wanted language play first in many files, by queueing
// a rewrite of each. What to change is decided when its turn comes.
func (s *Server) checkAudio(w http.ResponseWriter, r *http.Request) {
	ids, ok := checkIDs(w, r)
	if !ok {
		return
	}
	other := lang.Normalize(r.URL.Query().Get("audio"))
	for _, id := range ids {
		mf, err := s.Store.GetMediaFile(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			s.internal(w, "get media file", err)
			return
		}
		s.startAudio(mf, true, func(ctx context.Context) (*importer.AudioInfo, []int, error) {
			info, err := importer.ReadAudio(ctx, s.libraryPath(mf))
			if err != nil {
				return nil, nil, errors.New("the file is missing from the library folder")
			}
			keep := info.First(s.audioPrefs(ctx, mf.TitleID, other))
			if info.Problem != "" {
				return nil, nil, errors.New(strings.ToLower(info.Problem[:1]) + strings.TrimSuffix(info.Problem[1:], "."))
			}
			return info, keep, nil
		})
	}
	s.writeCheck(w, r, http.StatusAccepted)
}

// stopCheckAudio stops what checkAudio queued, and forgets what failed.
// Files that are done stay as they are.
func (s *Server) stopCheckAudio(w http.ResponseWriter, r *http.Request) {
	x := &s.audioJobs
	x.mu.Lock()
	for id, j := range x.jobs {
		if j.bulk {
			j.stop()
			if j.State == "failed" {
				delete(x.jobs, id)
			}
		}
	}
	x.mu.Unlock()
	s.settle(func() bool {
		x.mu.Lock()
		defer x.mu.Unlock()
		for _, j := range x.jobs {
			if j.bulk && j.State != "failed" {
				return false
			}
		}
		return true
	})
	s.writeCheck(w, r, http.StatusOK)
}
