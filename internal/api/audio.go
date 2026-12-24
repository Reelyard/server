package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/reelyard/server/internal/events"
	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/lang"
	"github.com/reelyard/server/internal/store"
)

// Changing which audio tracks a library file has, and which plays first.

func (s *Server) routesAudio(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/files/{id}/audio", s.authed(s.getAudio))
	mux.Handle("POST /api/v1/files/{id}/audio", s.authed(s.changeAudio))
	mux.Handle("DELETE /api/v1/files/{id}/audio", s.authed(s.stopAudio))
}

// audioJobs are the files being rewritten, by media file id. They run one at
// a time, as each reads and writes a whole video.
type audioJobs struct {
	mu   sync.Mutex
	jobs map[int64]*audioJob
	turn chan struct{}
}

// audioJob is one rewrite. A finished one is gone; a failed one stays until
// it is dismissed or another starts.
type audioJob struct {
	State string // queued, copying, waiting (someone is watching), failed
	Error string
	bulk  bool // one of many, from the library check
	size  int64
	tmp   string // the copy being written
	stop  context.CancelFunc
}

// audioPoll is how often a finished copy looks whether the file is still watched.
var audioPoll = 5 * time.Second

func (j *audioJob) view() map[string]any {
	out := map[string]any{"state": j.State}
	if j.Error != "" {
		out["error"] = j.Error
	}
	if fi, err := os.Stat(j.tmp); j.State == "copying" && err == nil && j.size > 0 {
		out["percent"] = min(99, fi.Size()*100/j.size) // smaller at the end when tracks are removed
	}
	return out
}

func (s *Server) writeAudio(w http.ResponseWriter, r *http.Request, status int, id int64) {
	// The job first: if it ends right after, the file is already the new one.
	var job map[string]any
	s.audioJobs.mu.Lock()
	if j := s.audioJobs.jobs[id]; j != nil {
		job = j.view()
	}
	s.audioJobs.mu.Unlock()
	mf, err := s.Store.GetMediaFile(r.Context(), id)
	if err != nil {
		s.internal(w, "get media file", err)
		return
	}
	info, err := importer.ReadAudio(r.Context(), s.libraryPath(mf))
	if err != nil {
		writeError(w, http.StatusGone, "this file is missing from the library folder")
		return
	}
	writeJSON(w, status, map[string]any{"file": mf, "audio": info, "job": job})
}

func (s *Server) getAudio(w http.ResponseWriter, r *http.Request) {
	if mf, ok := s.mediaFile(w, r); ok {
		s.writeAudio(w, r, http.StatusOK, mf.ID)
	}
}

// changeAudio starts rewriting a file: `keep` lists the tracks to keep, by
// their place now, in their new order.
func (s *Server) changeAudio(w http.ResponseWriter, r *http.Request) {
	mf, ok := s.mediaFile(w, r)
	if !ok {
		return
	}
	var body struct {
		Version string `json:"version"`
		Keep    []int  `json:"keep"`
	}
	if !decode(w, r, &body) {
		return
	}
	info, err := importer.ReadAudio(r.Context(), s.libraryPath(mf))
	switch {
	case err != nil:
		writeError(w, http.StatusGone, "this file is missing from the library folder")
		return
	case info.Problem != "":
		writeError(w, http.StatusUnprocessableEntity, info.Problem)
		return
	case info.Version != body.Version:
		writeError(w, http.StatusConflict, "this file has changed; look at its tracks again")
		return
	}
	if err := info.Check(body.Keep); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.startAudio(mf, false, func(context.Context) (*importer.AudioInfo, []int, error) { return info, body.Keep, nil }) {
		writeError(w, http.StatusConflict, "this file's audio is already being changed")
		return
	}
	s.writeAudio(w, r, http.StatusAccepted, mf.ID)
}

// audioPlan says how to change a file, when its turn comes. No tracks to
// keep means that nothing has to change after all.
type audioPlan func(context.Context) (info *importer.AudioInfo, keep []int, err error)

// startAudio queues a rewrite, unless the file has one already.
func (s *Server) startAudio(mf *store.MediaFile, bulk bool, plan audioPlan) bool {
	x := &s.audioJobs
	x.mu.Lock()
	defer x.mu.Unlock()
	if j := x.jobs[mf.ID]; j != nil && j.State != "failed" {
		return false
	}
	if x.jobs == nil {
		x.jobs, x.turn = map[int64]*audioJob{}, make(chan struct{}, 1)
	}
	ctx, stop := context.WithCancel(context.Background())
	j := &audioJob{State: "queued", bulk: bulk, size: mf.Size, stop: stop}
	x.jobs[mf.ID] = j
	go func() {
		select {
		case <-s.closing:
			stop()
		case <-ctx.Done():
		}
	}()
	go s.runAudio(ctx, j, mf, plan)
	return true
}

func (s *Server) runAudio(ctx context.Context, j *audioJob, mf *store.MediaFile, plan audioPlan) {
	defer j.stop()
	x := &s.audioJobs
	set := func(state string) {
		x.mu.Lock()
		j.State = state
		x.mu.Unlock()
	}
	var info *importer.AudioInfo
	var keep []int
	run := func() error {
		// One of many: let the others go first while this one is watched.
		for j.bulk && s.Readers.Busy(mf.Path) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(audioPoll):
			}
		}
		select {
		case x.turn <- struct{}{}:
			defer func() { <-x.turn }()
		case <-ctx.Done():
			return ctx.Err()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		release, ok := s.Readers.Claim(mf.Path)
		if !ok {
			return errors.New("it is being replaced by another release")
		}
		defer release()
		set("copying")
		var err error
		if info, keep, err = plan(ctx); err != nil || len(keep) == 0 {
			return err
		}
		return importer.ChangeAudio(ctx, s.Store, s.Config.LibraryDir, mf, info.Version, keep,
			func(tmp string) {
				x.mu.Lock()
				j.tmp = tmp
				x.mu.Unlock()
			},
			func(ctx context.Context) error {
				for s.Readers.Busy(mf.Path) {
					set("waiting")
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(audioPoll):
					}
				}
				return nil
			})
	}
	err := run()
	stopped := ctx.Err() != nil && err != nil
	if err == nil {
		s.check.look(context.WithoutCancel(ctx), s, mf.ID)
	}
	x.mu.Lock()
	if err == nil || stopped {
		delete(x.jobs, mf.ID)
	} else {
		j.State, j.Error = "failed", err.Error()
	}
	x.mu.Unlock()
	switch {
	case stopped || err == nil && len(keep) == 0:
	case err != nil:
		s.Log.Warn("change audio", "file", mf.ID, "err", err)
		s.activity("error", mf.TitleID, fmt.Sprintf("Couldn't change the audio of %s: %s", mf.TitleName, err))
	default:
		s.activity("info", mf.TitleID, fmt.Sprintf("Changed the audio of %s: %s", mf.TitleName, audioChange(info.Tracks, keep)))
		if s.MediaServers != nil {
			s.MediaServers.Kick()
		}
	}
}

func audioName(t importer.AudioTrack) string {
	if t.Lang == "" {
		return "an unnamed language"
	}
	return lang.Name(t.Lang)
}

// audioChange says what changed: "Portuguese plays first; removed French".
func audioChange(tracks []importer.AudioTrack, keep []int) string {
	kept, removed := map[int]bool{}, []string{}
	for _, k := range keep {
		kept[k] = true
	}
	for i, t := range tracks {
		if !kept[i] {
			removed = append(removed, audioName(t))
		}
	}
	out := audioName(tracks[keep[0]]) + " plays first"
	if len(removed) > 0 {
		out += "; removed " + strings.Join(removed, ", ")
	}
	return out
}

// activity adds a line to the activity log.
func (s *Server) activity(level, titleID, msg string) {
	a, err := s.Store.AddActivity(context.Background(), level, "import", titleID, msg)
	if err == nil && s.Bus != nil {
		s.Bus.Publish(events.Event{Type: "activity", Data: a})
	}
}

// stopAudio stops a rewrite, leaving the file as it was, or dismisses a failed one.
func (s *Server) stopAudio(w http.ResponseWriter, r *http.Request) {
	mf, ok := s.mediaFile(w, r)
	if !ok {
		return
	}
	x := &s.audioJobs
	x.mu.Lock()
	j := x.jobs[mf.ID]
	if j != nil && j.State == "failed" {
		delete(x.jobs, mf.ID)
	}
	x.mu.Unlock()
	if j != nil {
		j.stop()
		for i := 0; i < 50; i++ { // so the answer shows it gone
			x.mu.Lock()
			gone := x.jobs[mf.ID] != j
			x.mu.Unlock()
			if gone {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	s.writeAudio(w, r, http.StatusOK, mf.ID)
}
