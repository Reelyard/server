package importer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reelyard/server/internal/store"
)

// Changing the audio tracks of a video that is already in the library.

// Readers knows which library files are being read, so that none is replaced
// under someone watching it: players ask for a file piece by piece, and the
// pieces of the new one lie elsewhere. The zero value is ready to use.
type Readers struct {
	mu   sync.Mutex
	open map[string]int
	last map[string]time.Time
	held map[string]bool
}

// Claim reserves a file for whoever wants to replace it, until done is
// called; ok is false when someone else has. It has nothing to do with Busy.
func (r *Readers) Claim(rel string) (done func(), ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held[rel] {
		return nil, false
	}
	if r.held == nil {
		r.held = map[string]bool{}
	}
	r.held[rel] = true
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.held, rel)
	}, true
}

// readersQuiet is how long after the last read a file counts as not watched.
var readersQuiet = 2 * time.Minute

// Start notes that the file at a library-relative path is being read, until
// the returned func is called.
func (r *Readers) Start(rel string) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open == nil {
		r.open, r.last = map[string]int{}, map[string]time.Time{}
	}
	r.open[rel]++
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.open[rel]--; r.open[rel] <= 0 {
			delete(r.open, rel)
		}
		for p, t := range r.last {
			if time.Since(t) > readersQuiet {
				delete(r.last, p)
			}
		}
		r.last[rel] = time.Now()
	}
}

// Busy says whether the file is being watched.
func (r *Readers) Busy(rel string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, read := r.last[rel]
	return r.open[rel] > 0 || read && time.Since(t) < readersQuiet
}

// AudioInfo is what a video's audio is now.
type AudioInfo struct {
	Tracks []AudioTrack `json:"tracks"`
	// Version names this state of the file: a change is asked for with it, so
	// it can't hit a file that has changed since.
	Version string `json:"version"`
	// Problem says why Reelyard can't change this file's audio.
	Problem string `json:"problem,omitempty"`
	probe   Probe
}

func fileVersion(fi os.FileInfo) string {
	return strconv.FormatInt(fi.Size(), 36) + "-" + strconv.FormatInt(fi.ModTime().UnixNano(), 36)
}

// Current says whether the file is still the one that was read.
func (a *AudioInfo) Current(file string) bool {
	fi, err := os.Stat(file)
	return err == nil && fileVersion(fi) == a.Version
}

// ReadAudio looks at a library file's audio tracks.
func ReadAudio(ctx context.Context, file string) (*AudioInfo, error) {
	fi, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	info := &AudioInfo{Tracks: []AudioTrack{}, Version: fileVersion(fi)}
	pr, ok, err := ProbeFile(ctx, file)
	switch {
	case !ok:
		info.Problem = "Install FFmpeg on the server to see and change audio tracks."
		return info, nil
	case err != nil:
		info.Problem = "This file can't be read."
		return info, nil
	}
	info.probe = pr
	info.Tracks = append(info.Tracks, pr.AudioTracks...)
	ext := strings.ToLower(filepath.Ext(file))
	if !remuxExts[ext] {
		info.Problem = strings.ToUpper(strings.TrimPrefix(ext, ".")) + " files can't be changed: only MKV, WebM, MP4, M4V and MOV."
	} else if _, err := exec.LookPath("ffmpeg"); err != nil {
		info.Problem = "Install FFmpeg on the server to change audio tracks."
	}
	return info, nil
}

// ErrAudioChoice is a set of tracks that can't be kept, or changes nothing.
var ErrAudioChoice = errors.New("choose at least one audio track, and change something")

// Check says whether the audio tracks in keep, in that order, are a change that can be made.
func (a *AudioInfo) Check(keep []int) error {
	if len(keep) == 0 {
		return ErrAudioChoice
	}
	same, otherDefault := len(keep) == len(a.Tracks), false
	for i, k := range keep {
		if k < 0 || k >= len(a.Tracks) || slices.Contains(keep[:i], k) {
			return ErrAudioChoice
		}
		same = same && i == k
		otherDefault = otherDefault || i > 0 && a.Tracks[k].Default
	}
	if same && (a.Tracks[0].Default || !otherDefault) {
		return ErrAudioChoice
	}
	return nil
}

// First is the order of tracks, for ChangeAudio, that makes the best of the
// preferred languages play first; nil when it does already, or there is none.
func (a *AudioInfo) First(prefs []string) []int {
	pick, want := audioPlan(a.Tracks, prefs)
	if !want {
		return nil
	}
	return firstOf(a.Tracks, pick)
}

// Has says whether the video has a language's audio. It isn't sure when it
// hasn't, but some track doesn't say its language.
func (a *AudioInfo) Has(l string) (has, sure bool) {
	sure = true
	for _, t := range a.Tracks {
		if t.inLanguage(l) {
			return true, true
		}
		sure = sure && t.Lang != ""
	}
	return false, sure
}

// ErrFileChanged means a library file isn't the one the change was meant for.
var ErrFileChanged = errors.New("the file has changed in the meantime")

// ChangeAudio rewrites a library file with the audio tracks in keep, in that
// order; the first one plays first. Nothing is re-encoded. The download it
// came from is a separate name for the old file, so that keeps sharing.
// The new file is checked, and waits for ready, before it replaces the old.
func ChangeAudio(ctx context.Context, st *store.Store, libraryDir string, mf *store.MediaFile, version string, keep []int,
	started func(string), ready func(context.Context) error) error {
	file := filepath.Join(libraryDir, filepath.FromSlash(mf.Path))
	info, err := ReadAudio(ctx, file)
	if err != nil {
		return err
	}
	if info.Version != version {
		return ErrFileChanged
	}
	if info.Problem != "" {
		return errors.New(info.Problem)
	}
	if err := info.Check(keep); err != nil {
		return err
	}
	fi, err := os.Stat(file)
	if err != nil {
		return err
	}
	if err := roomForCopy(filepath.Dir(file), fi.Size()); err != nil {
		return err
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return err
	}
	err = remuxAudio(ctx, ffmpeg, file, file, info.probe, keep, started, func(ctx context.Context) error {
		if ready != nil {
			if err := ready(ctx); err != nil {
				return err
			}
		}
		if now, err := os.Stat(file); err != nil || fileVersion(now) != version {
			return ErrFileChanged
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	// The file is replaced: record it even if Reelyard is stopping.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	pr, ok, err := ProbeFile(ctx, file)
	if err != nil || !ok {
		return fmt.Errorf("read the changed file: %w", err)
	}
	if fi, err = os.Stat(file); err != nil {
		return err
	}
	return st.SetMediaAudio(ctx, mf.ID, fi.Size(), MethodRemux, pr.AudioLangs, pr.AudioCodecs, pr.EmbeddedSubs, pr.SubTracks)
}
