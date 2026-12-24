package importer

import (
	"context"
	"errors"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/reelyard/server/internal/store"
)

// Whether a subtitle belongs to a video. Two subtitles of the same video, in
// any languages, have people talking at the same moments; those of different
// videos don't, not even when they are moved or played at another speed.

const (
	speechStep = 100 // ms per bit
	speechMax  = 6 * 3600 * 1000 / speechStep
	// matchShift is how far apart two versions of a video may start.
	matchShift = 60 * 1000 / speechStep
)

// speeds are how much slower a subtitle may have to run: films are sped up
// from 24 (or 23.976) to 25 frames a second for European television.
var speeds = []float64{1, 25 / 23.976, 23.976 / 25, 25. / 24, 24. / 25}

// speech is when someone talks in a subtitle.
type speech struct {
	from, to []int // ms, per line
}

var notSpeech = regexp.MustCompile(`\[[^\]]*\]|\([^)]*\)|♪[^♪]*♪?|<[^>]+>|\{\\[^}]*\}|[\s♪-]+`)

// speechOf reads an SRT. Sounds described for the hard of hearing and songs
// are left out: few translations have them.
func speechOf(srt []byte) speech {
	var s speech
	for _, block := range strings.Split(string(srt), "\n\n") {
		lines := strings.SplitN(strings.TrimLeft(block, "\n"), "\n", 3)
		if len(lines) < 3 || notSpeech.ReplaceAllString(lines[2], "") == "" {
			continue
		}
		m := srtTimes.FindStringSubmatch(lines[1])
		if m == nil {
			continue
		}
		from, to := srtMs(m[1:5]), srtMs(m[5:9])
		if to <= from || to-from > 20000 {
			continue
		}
		s.from, s.to = append(s.from, from), append(s.to, to)
	}
	return s
}

// bitmap has a bit per step, set while someone talks, and starts pad steps early.
func (s speech) bitmap(speed float64, pad int) (b []uint64, first, last int) {
	first = -1
	for i := range s.from {
		f, t := int(float64(s.from[i])*speed)/speechStep+pad, int(float64(s.to[i])*speed)/speechStep+pad
		if t >= speechMax {
			break
		}
		for len(b) <= t/64 {
			b = append(b, 0)
		}
		for k := f; k < t; k++ {
			b[k/64] |= 1 << (k % 64)
		}
		if first < 0 {
			first = f
		}
		last = max(last, t)
	}
	return b, first, last
}

// likeness is how well two subtitles' talking coincides, from about 0 for
// different videos to 1, with the best shift (ms) and speed for b.
func likeness(a, b speech) (best float64, shift int, speed float64) {
	speed = 1
	x, xf, xl := a.bitmap(1, matchShift)
	for _, sp := range speeds {
		y, yf, yl := b.bitmap(sp, 0)
		for o := 0; o <= 2*matchShift; o++ {
			// Only where both have something: one may miss the start or the end.
			lo, hi := max(xf, yf+o), min(xl, yl+o)
			n := float64(hi - lo)
			if hi-lo < min(xl-xf, yl-yf)*3/4 || hi <= lo {
				continue
			}
			ca, cb, both := overlap(x, y, o, lo, hi)
			d := math.Sqrt(ca * (n - ca) * cb * (n - cb))
			if d == 0 {
				continue
			}
			if r := (n*both - ca*cb) / d; r > best {
				best, shift, speed = r, (o-matchShift)*speechStep, sp
			}
		}
	}
	return best, shift, speed
}

// overlap counts the bits of x, of y moved up by o, and of both, from lo to hi.
func overlap(x, y []uint64, o, lo, hi int) (cx, cy, both float64) {
	at := func(b []uint64, i int) uint64 {
		if i < 0 || i >= len(b) {
			return 0
		}
		return b[i]
	}
	var nx, ny, nb int
	for w := lo / 64; w <= (hi-1)/64; w++ {
		mask := ^uint64(0)
		if w == lo/64 {
			mask &= ^uint64(0) << (lo % 64)
		}
		if w == (hi-1)/64 {
			mask &= ^uint64(0) >> (63 - (hi-1)%64)
		}
		u := at(x, w) & mask
		v := at(y, w-o/64) << (o % 64)
		if o%64 > 0 {
			v |= at(y, w-o/64-1) >> (64 - o%64)
		}
		v &= mask
		nx, ny, nb = nx+bits.OnesCount64(u), ny+bits.OnesCount64(v), nb+bits.OnesCount64(u&v)
	}
	return float64(nx), float64(ny), float64(nb)
}

// Fit says how a subtitle goes with a video.
type Fit string

const (
	FitRight  Fit = "right"
	FitWrong  Fit = "wrong"  // it is another video's
	FitShort  Fit = "short"  // it ends long before the video does
	FitUnsure Fit = "unsure" // too little talking to tell, or too different a cut
)

const (
	sameVideo    = 0.5  // likeness from which two subtitles are of one video
	otherVideo   = 0.35 // and up to which they are not; real ones stay under 0.3
	clearLead    = 0.15 // how much better the best of several must be
	minLines     = 40
	noticeableMs = 300 // a smaller shift isn't worth changing
)

// Match is a subtitle compared with one from inside the video. For the right
// one, ShiftMs and Speed make it run along with the video.
type Match struct {
	Fit     Fit
	ShiftMs int
	Speed   float64
}

// Off says whether the subtitle is noticeably out of step.
func (m Match) Off() bool {
	return m.Fit == FitRight && (m.Speed != 1 || m.ShiftMs >= noticeableMs || m.ShiftMs <= -noticeableMs)
}

// Compare judges a subtitle by one that is known to be the video's, in any
// language. Both are SRT.
func Compare(ref, srt []byte, durationSec int) Match {
	a, b := speechOf(ref), speechOf(srt)
	m := Match{Fit: FitUnsure, Speed: 1}
	if n := len(b.to); n > 0 && durationSec > 600 && b.to[n-1] < durationSec*1000/2 {
		m.Fit = FitShort
		return m
	}
	if !alike(a, b) {
		return m
	}
	r, shift, speed := likeness(a, b)
	switch {
	case r >= sameVideo:
		return Match{FitRight, shift, speed}
	case r <= otherVideo:
		m.Fit = FitWrong
	}
	return m
}

// alike says whether two subtitles have enough in common to be compared.
func alike(a, b speech) bool {
	if len(a.from) < minLines || len(b.from) < minLines {
		return false
	}
	x, y := a.to[len(a.to)-1]-a.from[0], b.to[len(b.to)-1]-b.from[0]
	return x > y/2 && y > x/2
}

// Home finds which of several videos a subtitle belongs to, by a subtitle
// from inside each; -1 when none clearly is.
func Home(refs [][]byte, srt []byte) (int, Match) {
	b := speechOf(srt)
	best, at, second := 0.0, -1, 0.0
	m := Match{Fit: FitRight}
	for i, ref := range refs {
		a := speechOf(ref)
		if !alike(a, b) {
			continue
		}
		r, shift, speed := likeness(a, b)
		if r > best {
			best, second, at = r, best, i
			m.ShiftMs, m.Speed = shift, speed
		} else {
			second = max(second, r)
		}
	}
	if best < sameVideo || best-second < clearLead {
		return -1, Match{Fit: FitUnsure, Speed: 1}
	}
	return at, m
}

// InStep returns the subtitle running along with the video it was matched to.
func (m Match) InStep(srt []byte) []byte {
	if !m.Off() {
		return srt
	}
	if out, err := retime(srt, m.ShiftMs, m.Speed); err == nil {
		return out
	}
	return srt
}

// ErrNoReference means a video has no subtitles inside to compare with.
var ErrNoReference = errors.New("the video has no text subtitles inside to compare with")

// CanCompare says whether a video may have subtitles inside to compare with.
func CanCompare(mf *store.MediaFile) bool {
	return slices.ContainsFunc(mf.SubTracks, func(t store.SubTrack) bool { return t.Text && !t.Forced })
}

// Reference picks the subtitle to compare with among those ExtractSubtitles
// wrote to dir: English if it can be, since dubs are often subtitled apart.
func Reference(dir string, tracks []store.SubTrack) ([]byte, error) {
	order := slices.Clone(tracks)
	slices.SortStableFunc(order, func(a, b store.SubTrack) int {
		rank := func(t store.SubTrack) int {
			if sameBase(t.Lang, "en") {
				return 0
			}
			return 1
		}
		return rank(a) - rank(b)
	})
	for _, t := range order {
		if !t.Text || t.Forced {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(t.Stream)+".srt"))
		if err != nil {
			continue
		}
		if b, err = ToSRT(b); err == nil && len(speechOf(b).from) >= minLines {
			return b, nil
		}
	}
	return nil, ErrNoReference
}

// SetReference tells the importer how to read a subtitle from inside a
// video. Without it, subtitles are saved without being compared.
func (im *Importer) SetReference(f func(context.Context, *store.MediaFile) ([]byte, error)) {
	im.mu.Lock()
	defer im.mu.Unlock()
	im.reference = f
}

// comparer returns a func that judges subtitles for a video, which reads the
// video's own the first time.
func (im *Importer) comparer(ctx context.Context, mf *store.MediaFile) func(srt []byte) Match {
	im.mu.Lock()
	read := im.reference
	im.mu.Unlock()
	var ref []byte
	asked := false
	return func(srt []byte) Match {
		if !asked && read != nil && CanCompare(mf) {
			var err error
			if ref, err = read(ctx, mf); err != nil && !errors.Is(err, ErrNoReference) {
				im.o.Log.Warn("compare subtitles", "media", mf.ID, "err", err)
			}
		}
		asked = true
		return Compare(ref, srt, mf.DurationSec)
	}
}

// maxTries is how many of the offered subtitles are fetched for one language.
const maxTries = 6

// choose fetches offers until one belongs to the video, and falls back to one
// that can't be told. misfits counts those of other videos; err is the last
// that couldn't be fetched.
func (im *Importer) choose(ctx context.Context, tries []candidate, compare func([]byte) Match) (c candidate, srt []byte, misfits int, err error) {
	var spare Fit
	for _, t := range tries[:min(maxTries, len(tries))] {
		b, ferr := fetchSubtitle(ctx, im.o.HTTP, t.Sub.URL)
		if ferr != nil {
			err = ferr
			continue
		}
		m := compare(b)
		switch m.Fit {
		case FitRight:
			return t, m.InStep(b), misfits, nil
		case FitWrong:
			misfits++
		default:
			if srt == nil || spare == FitShort && m.Fit == FitUnsure {
				c, srt, spare = t, b, m.Fit
			}
		}
	}
	return c, srt, misfits, err
}

// Covered says whether a video has subtitles in a language that Reelyard
// didn't save: inside it, or put next to it by someone else.
func (im *Importer) Covered(mf *store.MediaFile, l string) bool {
	return hasBuiltIn(mf, l) || im.hasOtherSub(mf, l)
}

// SameLanguage says whether a subtitle in one language does for the other.
func SameLanguage(a, b string) bool {
	_, ok := matches(a, b)
	return ok
}
