package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/store"
)

// Comparing the saved subtitles with the ones inside the videos: suppliers
// number episodes in different ways, so some are for another episode.

// matchRun is the current or last comparison.
type matchRun struct {
	Running bool   `json:"running"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Title   string `json:"title,omitempty"`
	Error   string `json:"error,omitempty"`
	Stopped bool   `json:"stopped,omitempty"`
	Right   int    `json:"right"` // subtitles that are as they should be
	Blind   int    `json:"blind"` // subtitles of videos with nothing inside to compare with
	Failed  int    `json:"failed"`
	// Rows are the subtitles with something wrong. The slice is replaced,
	// never changed in place.
	Rows      []matchRow `json:"rows"`
	stop      context.CancelFunc
	repairing bool
}

func (m matchRun) view() matchRun {
	if m.Rows == nil {
		m.Rows = []matchRow{}
	}
	return m
}

// matchRow is a saved subtitle that isn't as it should be.
type matchRow struct {
	ID        int64  `json:"id"` // the subtitle's
	FileID    int64  `json:"fileId"`
	TitleType string `json:"titleType"`
	TitleID   string `json:"titleId"`
	TitleName string `json:"titleName"`
	Path      string `json:"path"` // the video's
	Lang      string `json:"lang"`
	Source    string `json:"source"`
	// State is move, when it belongs to the video To; remove, when it is of
	// another video that doesn't need it or isn't in the library; retime, when
	// it is out of step; own, when it is wrong but the user's; and short or
	// unsure, about which Reelyard does nothing.
	State string `json:"state"`
	To    string `json:"to,omitempty"` // title id
	// Known: To is where it belongs, though it isn't needed there.
	Known bool `json:"known,omitempty"`

	home  int64 // To's file
	match importer.Match
	sum   [sha256.Size]byte
}

func (r matchRow) repairable() bool {
	return r.State == "move" || r.State == "remove" || r.State == "retime"
}

// reference reads a text subtitle from inside a video.
func (s *Server) reference(ctx context.Context, mf *store.MediaFile) ([]byte, error) {
	var text []store.SubTrack
	for _, t := range mf.SubTracks {
		if t.Text {
			text = append(text, t)
		}
	}
	if !importer.CanCompare(mf) {
		return nil, importer.ErrNoReference
	}
	dir, job, err := s.extract(mf, text)
	if err != nil {
		return nil, err
	}
	if job != nil {
		select {
		case <-job.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if job.err != nil {
			return nil, job.err
		}
	}
	return importer.Reference(dir, text)
}

func (s *Server) startMatch(w http.ResponseWriter, r *http.Request) {
	files, err := s.Store.ListMediaFiles(r.Context(), "")
	if err != nil {
		s.internal(w, "list library", err)
		return
	}
	c := &s.check
	c.mu.Lock()
	if c.match.Running || c.match.repairing {
		c.mu.Unlock()
		writeError(w, http.StatusConflict, "Reelyard is already comparing subtitles")
		return
	}
	ctx, stop := s.background()
	c.match = matchRun{Running: true, stop: stop}
	for _, mf := range files {
		if len(mf.Subtitles) > 0 {
			c.match.Total++
		}
	}
	c.mu.Unlock()
	go s.runMatch(ctx, stop, files)
	s.writeCheck(w, r, http.StatusAccepted)
}

func (s *Server) stopMatch(w http.ResponseWriter, r *http.Request) {
	c := &s.check
	c.mu.Lock()
	if c.match.Running {
		c.match.stop()
	}
	c.mu.Unlock()
	s.settle(func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.match.Running
	})
	s.writeCheck(w, r, http.StatusOK)
}

func (s *Server) runMatch(ctx context.Context, stop context.CancelFunc, files []*store.MediaFile) {
	defer stop()
	c := &s.check
	update := func(f func(m *matchRun)) {
		c.mu.Lock()
		defer c.mu.Unlock()
		f(&c.match)
	}
	refs := map[int64][]byte{} // nil when there is none
	read := func(mf *store.MediaFile) []byte {
		if ref, ok := refs[mf.ID]; ok {
			return ref
		}
		update(func(m *matchRun) { m.Title = mf.TitleName })
		s.probeIfNeeded(ctx, mf)
		ref, err := s.reference(ctx, mf)
		if err != nil && ctx.Err() == nil && !errors.Is(err, importer.ErrNoReference) {
			s.Log.Warn("compare subtitles", "file", mf.ID, "err", err)
		}
		if ctx.Err() == nil {
			refs[mf.ID] = ref
		}
		return ref
	}

	// First every saved subtitle with its own video.
	rows := []matchRow{}
	wrong := map[int64]bool{} // subtitles that will leave their place
	texts := map[int64][]byte{}
	for _, mf := range files {
		if ctx.Err() != nil {
			break
		}
		if len(mf.Subtitles) == 0 {
			continue
		}
		ref := read(mf)
		if ctx.Err() != nil {
			break
		}
		for _, sf := range mf.Subtitles {
			srt, err := importer.ReadSubtitle(s.Config.LibraryDir, sf.Path)
			if err != nil {
				update(func(m *matchRun) { m.Failed++ })
				continue
			}
			mine := sf.Source == importer.SourceUpload || sf.ShiftMs != 0
			row := matchRow{ID: sf.ID, FileID: mf.ID, TitleType: mf.TitleType, TitleID: mf.TitleID, TitleName: mf.TitleName, Path: mf.Path,
				Lang: sf.Lang, Source: sf.Source, match: importer.Compare(ref, srt, mf.DurationSec), sum: sha256.Sum256(srt)}
			switch {
			case row.match.Fit == importer.FitShort:
				row.State = "short"
			case ref == nil && mine:
				update(func(m *matchRun) { m.Blind++ })
				continue
			case ref == nil:
				row.State, texts[sf.ID] = "blind", srt
			case row.match.Fit == importer.FitUnsure:
				row.State = "unsure"
			case row.match.Fit == importer.FitWrong && mine:
				row.State = "own"
			case row.match.Fit == importer.FitWrong:
				row.State, wrong[sf.ID], texts[sf.ID] = "remove", true, srt
			case row.match.Off() && !mine:
				row.State = "retime"
			default:
				update(func(m *matchRun) { m.Right++ })
				continue
			}
			rows = append(rows, row)
		}
		update(func(m *matchRun) { m.Done++ })
	}

	// Then those of another video with the other episodes of their series.
	series := func(id string) string { show, _, _ := strings.Cut(id, ":"); return show }
	siblings := map[string][]*store.MediaFile{}
	for _, r := range rows {
		if r.State == "remove" && r.TitleType == "series" {
			siblings[series(r.TitleID)] = nil
		}
	}
	more, byID := 0, map[int64]*store.MediaFile{}
	for _, mf := range files {
		byID[mf.ID] = mf
		if _, ok := siblings[series(mf.TitleID)]; ok && mf.TitleType == "series" {
			siblings[series(mf.TitleID)] = append(siblings[series(mf.TitleID)], mf)
			if _, done := refs[mf.ID]; !done {
				more++
			}
		}
	}
	update(func(m *matchRun) { m.Total += more })
	for _, eps := range siblings {
		for _, mf := range eps {
			if _, done := refs[mf.ID]; done || ctx.Err() != nil {
				continue
			}
			read(mf)
			if ctx.Err() == nil {
				update(func(m *matchRun) { m.Done++ })
			}
		}
	}
	type place struct {
		file int64
		lang string
	}
	// Where each belongs. One whose own video can't be compared is only known
	// to be wrong when it clearly is another episode's.
	for i := range rows {
		r := &rows[i]
		eps := siblings[series(r.TitleID)]
		if ctx.Err() != nil || r.State != "remove" && r.State != "blind" || len(eps) == 0 {
			continue
		}
		inside := make([][]byte, len(eps))
		for k, mf := range eps {
			inside[k] = refs[mf.ID]
		}
		if at, m := importer.Home(inside, texts[r.ID]); at >= 0 {
			r.State, r.To, r.home, r.match, wrong[r.ID] = "remove", eps[at].TitleID, eps[at].ID, m, true
		}
	}
	// It goes there unless there is one already.
	taken := map[place]bool{}
	for i := range rows {
		r := &rows[i]
		if r.home == 0 {
			continue
		}
		mf := byID[r.home]
		p := place{r.home, r.Lang}
		if taken[p] || s.Importer.Covered(mf, r.Lang) || slices.ContainsFunc(mf.Subtitles, func(sf store.SubtitleFile) bool {
			return importer.SameLanguage(r.Lang, sf.Lang) && !wrong[sf.ID]
		}) {
			r.Known = true
			continue
		}
		taken[p], r.State = true, "move"
	}
	rows = slices.DeleteFunc(rows, func(r matchRow) bool {
		if r.State == "blind" {
			update(func(m *matchRun) { m.Blind++ })
		}
		return r.State == "blind"
	})

	update(func(m *matchRun) {
		m.Running, m.Title, m.Stopped = false, "", ctx.Err() != nil
		if m.Stopped {
			// Without having seen every episode, a subtitle's place isn't sure.
			rows = slices.DeleteFunc(rows, func(r matchRow) bool { return r.State == "remove" || r.State == "move" })
		}
		m.Rows = rows
	})
}

// repairMatch puts the chosen subtitles where they belong. Those of videos
// the library doesn't have, or that aren't needed there, are removed.
func (s *Server) repairMatch(w http.ResponseWriter, r *http.Request) {
	ids, ok := checkIDs(w, r)
	if !ok {
		return
	}
	c := &s.check
	c.mu.Lock()
	if c.match.Running || c.match.repairing || c.subs.Running {
		c.mu.Unlock()
		writeError(w, http.StatusConflict, "wait until Reelyard is done looking for and comparing subtitles")
		return
	}
	c.match.repairing = true
	rows := c.match.Rows
	c.mu.Unlock()
	// Finished even when the browser leaves: half a repair is worse.
	res := s.repair(context.WithoutCancel(r.Context()), rows, ids)
	c.mu.Lock()
	c.match.repairing = false
	c.match.Rows = slices.DeleteFunc(slices.Clone(rows), func(r matchRow) bool { return res.done[r.ID] })
	c.match.Right += res.right
	c.match.Error = ""
	if res.skipped > 0 {
		c.match.Error = fmt.Sprintf("%d couldn't be repaired, because something changed since they were compared. Compare again.", res.skipped)
	}
	c.mu.Unlock()
	if len(res.done) > 0 {
		s.activity("info", "", fmt.Sprintf("Repaired subtitles: moved %d to the right episode, fixed the timing of %d, removed %d of other videos", res.moved, res.retimed, res.removed))
	}
	s.writeCheck(w, r, http.StatusOK)
}

type repairResult struct {
	done                                    map[int64]bool
	moved, retimed, removed, right, skipped int
}

func (s *Server) repair(ctx context.Context, rows []matchRow, ids []int64) repairResult {
	res := repairResult{done: map[int64]bool{}}
	type job struct {
		matchRow
		file *store.SubtitleFile
		srt  []byte
	}
	// Everything is read before anything is written: subtitles swap places.
	jobs, leaving := []job{}, map[int64]bool{}
	for _, row := range rows {
		if !slices.Contains(ids, row.ID) || !row.repairable() {
			continue
		}
		sf, err := s.Store.GetSubtitleFile(ctx, row.ID)
		if err != nil {
			res.skipped++
			continue
		}
		srt, err := importer.ReadSubtitle(s.Config.LibraryDir, sf.Path)
		if err != nil || sf.MediaFileID != row.FileID || sha256.Sum256(srt) != row.sum {
			res.skipped++
			continue
		}
		jobs = append(jobs, job{row, sf, srt})
		if row.State != "retime" {
			leaving[row.ID] = true
		}
	}
	// A place is free when nothing is there, or only something that leaves. A
	// subtitle that can't go keeps its own place, which may stop another.
	for again := true; again; {
		again = false
		jobs = slices.DeleteFunc(jobs, func(j job) bool {
			if j.State != "move" {
				return false
			}
			mf, err := s.Store.GetMediaFile(ctx, j.home)
			if err == nil && !s.Importer.Covered(mf, j.Lang) && !slices.ContainsFunc(mf.Subtitles, func(sf store.SubtitleFile) bool {
				return importer.SameLanguage(j.Lang, sf.Lang) && !leaving[sf.ID]
			}) {
				return false
			}
			delete(leaving, j.ID)
			res.skipped++
			again = true
			return true
		})
	}
	written := map[string]bool{}
	for _, j := range jobs {
		if j.State == "remove" {
			continue
		}
		to := j.FileID
		if j.State == "move" {
			to = j.home
		}
		mf, err := s.Store.GetMediaFile(ctx, to)
		if err == nil {
			err = importer.SaveSubtitle(ctx, s.Store, s.Config.LibraryDir, mf, j.Lang, j.match.InStep(j.srt), j.Source, j.file.SourceID)
		}
		if err != nil {
			s.Log.Warn("repair subtitle", "subtitle", j.ID, "err", err)
			res.skipped++
			delete(leaving, j.ID)
			continue
		}
		written[importer.SubtitlePath(mf.Path, j.Lang)] = true
		res.done[j.ID] = true
		res.right++
		if j.State == "move" {
			res.moved++
		} else {
			res.retimed++
		}
	}
	for _, j := range jobs {
		if !leaving[j.ID] {
			continue
		}
		// Its place may have been taken by the right one already.
		if !written[j.file.Path] {
			if err := importer.DeleteSubtitle(ctx, s.Store, s.Config.LibraryDir, j.file); err != nil {
				s.Log.Warn("repair subtitle", "subtitle", j.ID, "err", err)
				res.skipped++
				continue
			}
		}
		if j.State == "remove" {
			res.removed++
		}
		res.done[j.ID] = true
	}
	return res
}
