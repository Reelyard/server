package importer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reelyard/server/internal/lang"
)

// MethodRemux is a library copy whose audio tracks were reordered, or some
// of them removed.
const MethodRemux = "remux"

// remuxExts are containers whose default-track flag players respect.
var remuxExts = map[string]bool{".mkv": true, ".webm": true, ".mp4": true, ".m4v": true, ".mov": true}

// asideTitle matches the names of tracks that aren't the film's own sound:
// commentaries, and descriptions for blind viewers.
var asideTitle = regexp.MustCompile(`(?i)comment|coment|kommentar|descri`)

// inLanguage says whether a track is the film's own sound in a language.
func (t AudioTrack) inLanguage(l string) bool {
	return t.Lang != "" && sameBase(lang.Normalize(l), t.Lang) && !asideTitle.MatchString(t.Title)
}

// preferredTrack returns the audio track to play first: one in the first
// preferred language the file has (the one already marked default if
// there are several), or -1.
func preferredTrack(tracks []AudioTrack, prefs []string) int {
	for _, want := range prefs {
		found := -1
		for i, t := range tracks {
			if !t.inLanguage(want) {
				continue
			}
			if found < 0 || (t.Default && !tracks[found].Default) {
				found = i
			}
		}
		if found >= 0 {
			return found
		}
	}
	return -1
}

// audioPlan says which track to move to the front, if any. Nothing
// changes when there's one audio track, no track in a preferred
// language, or the preferred one already plays first.
func audioPlan(tracks []AudioTrack, prefs []string) (int, bool) {
	if len(tracks) < 2 {
		return -1, false
	}
	pick := preferredTrack(tracks, prefs)
	if pick < 0 {
		return -1, false
	}
	if pick == 0 {
		others := false
		for _, t := range tracks[1:] {
			others = others || t.Default
		}
		if tracks[0].Default || !others {
			return -1, false
		}
	}
	return pick, true
}

func sameBase(a, b string) bool {
	x, _, _ := strings.Cut(a, "-")
	y, _, _ := strings.Cut(b, "-")
	return x == y
}

// firstOf is every audio track's place, with pick moved to the front.
func firstOf(tracks []AudioTrack, pick int) []int {
	keep := []int{pick}
	for i := range tracks {
		if i != pick {
			keep = append(keep, i)
		}
	}
	return keep
}

// remuxArgs builds the ffmpeg arguments that copy src to out unchanged,
// except that its audio tracks are the ones in keep, in that order, and only
// the first is marked default. Data streams are left out: in MP4 they hold
// the chapters, which ffmpeg writes again itself. The tracks in texts come
// from their SRT files.
func remuxArgs(src, out string, pr Probe, keep []int, texts []textTrack) []string {
	args := []string{"-nostdin", "-v", "error", "-y", "-i", src}
	for _, t := range texts {
		args = append(args, "-i", t.file)
	}
	var tags []string // for the tracks in texts
	n := 0            // streams placed so far
	var audio []int   // global index of each audio stream
	for g, typ := range pr.Streams {
		if typ == "audio" {
			audio = append(audio, g)
		}
	}
	placed := false
	for g, typ := range pr.Streams {
		switch {
		case typ == "data" || typ == "audio" && placed:
		case typ == "audio":
			placed = true
			for _, k := range keep {
				args = append(args, "-map", "0:"+strconv.Itoa(audio[k]))
				n++
			}
		default:
			from := "0:" + strconv.Itoa(g)
			if i := slices.IndexFunc(texts, func(t textTrack) bool { return t.stream == g }); i >= 0 {
				t, at := texts[i], strconv.Itoa(n)
				from = strconv.Itoa(i+1) + ":0"
				tags = append(tags, "-metadata:s:"+at, "language="+t.lang, "-metadata:s:"+at, "title="+t.title, "-disposition:"+at, t.disposition)
			}
			args = append(args, "-map", from)
			n++
		}
	}
	// Without "unofficial", ffmpeg drops Dolby Vision's description of the video.
	args = append(args, "-c", "copy", "-strict", "unofficial", "-max_muxing_queue_size", "9999", "-disposition:a:0", "+default")
	// Clear the default flag on the others, leaving their other flags alone.
	for n, k := range keep {
		if n > 0 && pr.AudioTracks[k].Default {
			args = append(args, "-disposition:a:"+strconv.Itoa(n), "-default")
		}
	}
	return append(append(args, tags...), out)
}

// remuxAudio writes a copy of src next to dst with the audio tracks in keep,
// checks it, and puts it at dst. A half-written file never appears under dst.
// started, when set, hears the name of the copy; ready, when set, is waited
// for before dst is replaced.
func remuxAudio(ctx context.Context, ffmpeg, src, dst string, pr Probe, keep []int, started func(string), ready func(context.Context) error) error {
	if len(pr.Streams) == 0 || len(keep) == 0 {
		return errors.New("no audio track to keep")
	}
	for i, k := range keep {
		if k < 0 || k >= len(pr.AudioTracks) || slices.Contains(keep[:i], k) {
			return fmt.Errorf("no audio track %d", k)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".reelyard-remux-*"+filepath.Ext(dst))
	if err != nil {
		return err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if started != nil {
		started(tmp.Name())
	}
	fctx, cancel := context.WithTimeout(ctx, 3*time.Hour)
	defer cancel()
	texts, err := convertUnknownSubs(fctx, src, filepath.Dir(dst), pr)
	defer func() {
		for _, t := range texts {
			os.Remove(t.file)
		}
	}()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(fctx, ffmpeg, remuxArgs(src, tmp.Name(), pr, keep, texts)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("ffmpeg: %s", msg)
	}
	// Check the result before it replaces anything.
	got, ok, err := ProbeFile(fctx, tmp.Name())
	if err != nil {
		return fmt.Errorf("the rewritten file can't be read: %w", err)
	}
	if ok {
		want := withoutData(pr.Streams) - len(pr.AudioTracks) + len(keep)
		if n := withoutData(got.Streams); len(got.AudioTracks) != len(keep) || n != want {
			return fmt.Errorf("the rewritten file has %d streams instead of %d", n, want)
		}
		for i, k := range keep {
			if a, b := got.AudioTracks[i], pr.AudioTracks[k]; a.Lang != b.Lang || a.Codec != b.Codec || a.Channels != b.Channels {
				return errors.New("the rewritten file's audio tracks aren't the expected ones")
			}
		}
		if d := got.DurationSec - pr.DurationSec; d > 2 || d < -2 {
			return fmt.Errorf("the rewritten file is %ds long instead of %ds", got.DurationSec, pr.DurationSec)
		}
	}
	_ = os.Chmod(tmp.Name(), 0o644)
	if ready != nil {
		if err := ready(ctx); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), dst)
}

func withoutData(streams []string) (n int) {
	for _, t := range streams {
		if t != "data" {
			n++
		}
	}
	return n
}

// placeAudioFirst puts src at dst like Place, but when the file has
// several audio tracks and the preferred language isn't the one that
// plays first, it writes a copy with that track first instead of a
// hardlink. lead is the language now playing first ("" when nothing was
// reordered); note explains a reorder that was wanted but failed.
func placeAudioFirst(ctx context.Context, src, dst string, pr Probe, prefs []string) (method, lead, note string, err error) {
	pick, want := audioPlan(pr.AudioTracks, prefs)
	ffmpeg, ferr := exec.LookPath("ffmpeg")
	if !want || ferr != nil || !remuxExts[strings.ToLower(filepath.Ext(dst))] {
		method, err = Place(src, dst)
		return method, "", "", err
	}
	lead = pr.AudioTracks[pick].Lang
	if di, serr := os.Stat(dst); serr == nil {
		si, err := os.Stat(src)
		if err != nil || !os.SameFile(si, di) {
			// An earlier reordered copy of this file is fine as it is.
			if got, ok, perr := ProbeFile(ctx, dst); ok && perr == nil && len(got.AudioTracks) == len(pr.AudioTracks) {
				if _, again := audioPlan(got.AudioTracks, prefs); !again && abs(got.DurationSec-pr.DurationSec) <= 2 {
					return MethodRemux, lead, "", nil
				}
			}
			method, err = Place(src, dst)
			return method, "", "", err
		}
		// dst is a hardlink from before: replace it with a reordered copy.
	}
	// The reordered file is a full copy: without room for it, place the
	// file as it is (a hardlink when the disk allows).
	if si, serr := os.Stat(src); serr == nil {
		if rerr := roomForCopy(filepath.Dir(dst), si.Size()); rerr != nil {
			method, err = Place(src, dst)
			return method, "", fmt.Sprintf("couldn't put the %s audio first (%v)", lang.Name(lead), rerr), err
		}
	}
	if rerr := remuxAudio(ctx, ffmpeg, src, dst, pr, firstOf(pr.AudioTracks, pick), nil, nil); rerr != nil {
		if ctx.Err() != nil {
			return "", "", "", ctx.Err()
		}
		method, err = Place(src, dst)
		return method, "", fmt.Sprintf("couldn't put the %s audio first (%v)", lang.Name(lead), rerr), err
	}
	return MethodRemux, lead, "", nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
