package importer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reelyard/server/internal/lang"
	"github.com/reelyard/server/internal/store"
)

// Subtitles inside a video, and changing the ones saved next to it.

// textSubs are the subtitle codecs that hold text. The others are pictures
// (Blu-ray, DVD, broadcast), which can't be turned into text.
var textSubs = []string{"subrip", "srt", "ass", "ssa", "mov_text", "webvtt", "text"}

// EnsureProbe checks a file imported before Reelyard kept all that ffprobe
// says about it, once. It does nothing without ffprobe.
func EnsureProbe(ctx context.Context, st *store.Store, libraryDir string, mf *store.MediaFile) error {
	if mf.AudioCodecs != nil && mf.SubTracks != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	pr, ok, err := ProbeFile(ctx, filepath.Join(libraryDir, filepath.FromSlash(mf.Path)))
	if !ok || err != nil {
		return err
	}
	if err := st.SetMediaProbe(ctx, mf.ID, pr.VideoCodec, pr.AudioCodecs, pr.SubTracks, pr.DurationSec); err != nil {
		return err
	}
	mf.AudioCodecs, mf.SubTracks = pr.AudioCodecs, pr.SubTracks
	if pr.VideoCodec != "" {
		mf.VideoCodec = pr.VideoCodec
	}
	if pr.DurationSec > 0 {
		mf.DurationSec = pr.DurationSec
	}
	return nil
}

// hasBuiltIn says whether the video itself has usable subtitles in a wanted
// language: apps can't show pictures, and forced ones only cover signs and
// foreign lines.
func hasBuiltIn(mf *store.MediaFile, w string) bool {
	if mf.SubTracks == nil {
		return hasLang(mf.EmbeddedSubs, w)
	}
	return slices.ContainsFunc(mf.SubTracks, func(t store.SubTrack) bool {
		_, ok := matches(w, t.Lang)
		return ok && t.Text && !t.Forced
	})
}

// ExtractSubtitles writes text subtitle tracks of src as SRT files, dir/<stream>.srt.
// ffmpeg has to read the whole video for it, so all are done in one go.
func ExtractSubtitles(ctx context.Context, src, dir string, tracks []store.SubTrack) error {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return errors.New("built-in subtitles need ffmpeg on the server")
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".extract-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	run := func(ts []store.SubTrack) error {
		args := []string{"-nostdin", "-v", "error", "-y", "-i", src}
		for _, t := range ts {
			args = append(args, "-map", "0:"+strconv.Itoa(t.Stream), "-c:s", "srt", "-f", "srt", filepath.Join(tmp, strconv.Itoa(t.Stream)+".srt"))
		}
		if out, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput(); err != nil {
			msg := strings.TrimSpace(string(out))
			return fmt.Errorf("ffmpeg: %w: %s", err, msg[strings.LastIndexByte(msg, '\n')+1:])
		}
		return nil
	}
	if err := run(tracks); err != nil {
		if len(tracks) == 1 || ctx.Err() != nil {
			return err
		}
		// One damaged track mustn't take the others with it.
		good := 0
		for _, t := range tracks {
			if run([]store.SubTrack{t}) == nil {
				good++
			} else {
				_ = os.Remove(filepath.Join(tmp, strconv.Itoa(t.Stream)+".srt"))
			}
		}
		if good == 0 {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	_ = os.RemoveAll(dir)
	return os.Rename(tmp, dir)
}

// SubtitleOffer is a subtitle a supplier has for a file.
type SubtitleOffer struct {
	Key      string `json:"key"`
	Supplier string `json:"supplier"`
	SourceID string `json:"sourceId"`
	Lang     string `json:"lang"`
	InUse    bool   `json:"inUse"`
}

func (c candidate) key() string {
	h := sha256.Sum256([]byte(c.Supplier + "\x00" + c.Sub.ID + "\x00" + c.Sub.URL))
	return hex.EncodeToString(h[:8])
}

// Offers lists what suppliers have for a file in one language, exact
// matches before regional variants.
func (im *Importer) Offers(ctx context.Context, mediaID int64, wanted string) ([]SubtitleOffer, error) {
	mf, err := im.o.Store.GetMediaFile(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	cands, err := im.offers(ctx, mf)
	if err != nil {
		return nil, err
	}
	im.mu.Lock()
	if im.offered == nil || len(im.offered) > 50 {
		im.offered = map[int64][]candidate{}
	}
	im.offered[mediaID] = cands
	im.mu.Unlock()
	out := []SubtitleOffer{}
	for _, c := range pick(wanted, cands) {
		used := slices.ContainsFunc(mf.Subtitles, func(s store.SubtitleFile) bool {
			return s.Source == c.Supplier && s.SourceID == c.Sub.ID && s.Lang == c.Lang
		})
		out = append(out, SubtitleOffer{Key: c.key(), Supplier: c.Supplier, SourceID: c.Sub.ID, Lang: c.Lang, InUse: used})
	}
	return out, nil
}

// ErrNoOffer means the chosen subtitle is no longer offered.
var ErrNoOffer = errors.New("this subtitle isn't offered any more; search again")

// UseOffer saves the subtitle with this key in place of the file's one in that language.
func (im *Importer) UseOffer(ctx context.Context, mediaID int64, key string) error {
	mf, err := im.o.Store.GetMediaFile(ctx, mediaID)
	if err != nil {
		return err
	}
	im.mu.Lock()
	cands := im.offered[mediaID]
	im.mu.Unlock()
	if cands == nil { // Reelyard restarted since the search
		if cands, err = im.offers(ctx, mf); err != nil {
			return err
		}
	}
	i := slices.IndexFunc(cands, func(c candidate) bool { return c.key() == key })
	if i < 0 {
		return ErrNoOffer
	}
	c := cands[i]
	srt, err := fetchSubtitle(ctx, im.o.HTTP, c.Sub.URL)
	if err != nil {
		return fmt.Errorf("%s didn't give this subtitle: %w", c.Supplier, err)
	}
	return SaveSubtitle(ctx, im.o.Store, im.o.LibraryDir, mf, c.Lang, srt, c.Supplier, c.Sub.ID)
}

// SaveSubtitle puts an SRT next to a video, replacing the one it has in that language.
func SaveSubtitle(ctx context.Context, st *store.Store, libraryDir string, mf *store.MediaFile, l string, srt []byte, source, sourceID string) error {
	rel := SubtitlePath(mf.Path, l)
	if err := writeFileAtomic(filepath.Join(libraryDir, filepath.FromSlash(rel)), srt); err != nil {
		return err
	}
	return st.UpsertSubtitleFile(ctx, store.SubtitleFile{MediaFileID: mf.ID, Lang: l, Path: rel, Source: source, SourceID: sourceID})
}

// DeleteSubtitle removes a saved subtitle and its file.
func DeleteSubtitle(ctx context.Context, st *store.Store, libraryDir string, sf *store.SubtitleFile) error {
	root, err := os.OpenRoot(libraryDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(filepath.FromSlash(sf.Path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return st.DeleteSubtitleFile(ctx, sf.ID)
}

// MoveSubtitle makes a saved subtitle appear ms later than it originally
// did, or earlier when negative.
func MoveSubtitle(ctx context.Context, st *store.Store, libraryDir string, sf *store.SubtitleFile, ms int) error {
	original, err := st.SubtitleOriginal(ctx, sf.ID)
	if err != nil {
		return err
	}
	if original == "" {
		b, err := ReadSubtitle(libraryDir, sf.Path)
		if err != nil {
			return err
		}
		original = string(b)
	}
	moved, err := ShiftSRT([]byte(original), ms)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(libraryDir, filepath.FromSlash(sf.Path)), moved); err != nil {
		return err
	}
	if ms == 0 {
		original = ""
	}
	return st.SetSubtitleShift(ctx, sf.ID, ms, original)
}

// ReadSubtitle reads a subtitle from the library folder as SRT.
func ReadSubtitle(libraryDir, rel string) ([]byte, error) {
	f, err := os.OpenInRoot(libraryDir, filepath.FromSlash(rel))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 10<<20))
	if err != nil {
		return nil, err
	}
	return ToSRT(b)
}

var srtTimes = regexp.MustCompile(`^(\d+):(\d\d):(\d\d),(\d{3}) --> (\d+):(\d\d):(\d\d),(\d{3})$`)

// srtMs is the time in the four numbers of srtTimes.
func srtMs(m []string) int {
	n := make([]int, 4)
	for i := range n {
		n[i], _ = strconv.Atoi(m[i])
	}
	return ((n[0]*60+n[1])*60+n[2])*1000 + n[3]
}

// ShiftSRT moves every line by ms. Lines that would end before the video
// starts are left out.
func ShiftSRT(b []byte, ms int) ([]byte, error) { return retime(b, ms, 1) }

// retime makes every time speed times as late, and then moves it by ms.
func retime(b []byte, ms int, speed float64) ([]byte, error) {
	srt, err := ToSRT(b)
	if err != nil {
		return nil, err
	}
	at := func(m []string) int { return int(math.Round(float64(srtMs(m))*speed)) + ms }
	clock := func(t int) string {
		t = max(t, 0)
		return fmt.Sprintf("%02d:%02d:%02d,%03d", t/3600000, t/60000%60, t/1000%60, t%1000)
	}
	var out strings.Builder
	n := 0
	for _, block := range strings.Split(strings.TrimRight(string(srt), "\n"), "\n\n") {
		lines := strings.SplitN(block, "\n", 3)
		if len(lines) < 2 {
			continue
		}
		m := srtTimes.FindStringSubmatch(lines[1])
		if m == nil || at(m[5:]) <= 0 {
			continue
		}
		n++
		body := ""
		if len(lines) == 3 {
			body = lines[2]
		}
		fmt.Fprintf(&out, "%d\n%s --> %s\n%s\n\n", n, clock(at(m[1:])), clock(at(m[5:])), body)
	}
	if n == 0 {
		return nil, errors.New("that would move every line to before the start")
	}
	return []byte(out.String()), nil
}

var markup = regexp.MustCompile(`<[^>]+>|\{\\[^}]*\}`)

// FirstLine returns the first spoken line of an SRT and when it appears, to
// check the timing by.
func FirstLine(srt []byte) (sec int, text string) {
	for _, block := range strings.Split(string(srt), "\n\n") {
		lines := strings.SplitN(block, "\n", 3)
		if len(lines) < 3 {
			continue
		}
		m := srtTimes.FindStringSubmatch(lines[1])
		text = strings.TrimSpace(markup.ReplaceAllString(strings.ReplaceAll(lines[2], "\n", " "), ""))
		if m == nil || text == "" {
			continue
		}
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		s, _ := strconv.Atoi(m[3])
		return (h*60+mi)*60 + s, text
	}
	return 0, ""
}

// TrackName is what an app calls a built-in subtitle: "English (forced)".
func TrackName(t store.SubTrack) string {
	name := lang.Name(t.Lang)
	if t.Lang == "" {
		name = "Unknown language"
		if t.Title != "" {
			return t.Title
		}
	}
	switch {
	case t.Forced:
		name += " (forced)"
	case t.HearingImpaired:
		name += " (for the hard of hearing)"
	}
	return name
}
