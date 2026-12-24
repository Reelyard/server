package importer

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reelyard/server/internal/store"
	"github.com/reelyard/server/internal/stremio"
	"github.com/reelyard/server/internal/suppliers"
)

// talk makes up the dialogue of a 20-minute video: the same seed talks at the
// same moments, word for word a little differently each time.
func talk(seed int64, words string) []byte {
	r, jitter := rand.New(rand.NewSource(seed)), rand.New(rand.NewSource(seed+int64(len(words))))
	var b strings.Builder
	at := 2000
	for n := 1; at < 1200_000; n++ {
		long := 800 + r.Intn(3000)
		if jitter.Intn(12) > 0 { // translators leave lines out
			from, to := at+jitter.Intn(200), at+long+jitter.Intn(300)
			fmt.Fprintf(&b, "%d\n%s --> %s\n%s %d\n\n", n, clockMs(from), clockMs(to), words, n)
		}
		at += long + 100 + r.Intn(1+r.Intn(9000))
	}
	return []byte(b.String())
}

func clockMs(t int) string {
	return fmt.Sprintf("%02d:%02d:%02d,%03d", t/3600000, t/60000%60, t/1000%60, t%1000)
}

func TestCompare(t *testing.T) {
	ref := talk(1, "Hello")
	if m := Compare(ref, talk(1, "Olá a todos"), 1200); m.Fit != FitRight || m.Off() {
		t.Errorf("the right one: %+v", m)
	}
	for seed := int64(2); seed < 30; seed++ {
		if m := Compare(ref, talk(seed, "Olá"), 1200); m.Fit != FitWrong {
			t.Errorf("another video's (%d): %+v", seed, m)
		}
	}
	// Late, and made for a video that runs at another speed.
	late, _ := retime(talk(1, "Olá a todos"), 5000, 1)
	fast, _ := retime(talk(1, "Olá a todos"), 1000, 24./25)
	for name, srt := range map[string][]byte{"late": late, "fast": fast} {
		m := Compare(ref, srt, 1200)
		if m.Fit != FitRight || !m.Off() {
			t.Errorf("%s: %+v", name, m)
			continue
		}
		if again := Compare(ref, m.InStep(srt), 1200); again.Fit != FitRight || again.Off() {
			t.Errorf("%s, put in step: %+v", name, again)
		}
	}
	// Not enough to tell.
	few := []byte("1\n00:00:01,000 --> 00:00:02,000\nHi\n\n")
	part := []byte(strings.Join(strings.Split(string(talk(1, "Olá")), "\n\n")[:60], "\n\n"))
	for name, c := range map[string]struct {
		ref, srt []byte
		sec      int
		want     Fit
	}{"no reference": {nil, ref, 1200, FitUnsure}, "a line": {few, ref, 0, FitUnsure}, "a part": {ref, part, 1200, FitShort}, "a part, unknown length": {ref, part, 0, FitUnsure}} {
		if m := Compare(c.ref, c.srt, c.sec); m.Fit != c.want || m.Off() {
			t.Errorf("%s: %+v, want %s", name, m, c.want)
		}
	}
}

func TestHome(t *testing.T) {
	refs := [][]byte{talk(1, "One"), nil, talk(2, "Two"), talk(3, "Three")}
	if at, m := Home(refs, talk(3, "Três")); at != 3 || m.Fit != FitRight {
		t.Errorf("home = %d, %+v", at, m)
	}
	if at, _ := Home(refs, talk(9, "Nove")); at != -1 {
		t.Errorf("a stranger's home = %d", at)
	}
	// The same video twice: which one can't be told.
	if at, _ := Home([][]byte{talk(3, "Threefold"), talk(3, "Three again, a bit different")}, talk(3, "Três")); at != -1 {
		t.Errorf("between twins = %d", at)
	}
}

func TestSpeechSkipsSounds(t *testing.T) {
	s := speechOf([]byte("1\n00:00:01,000 --> 00:00:02,000\n[door slams]\n\n2\n00:00:03,000 --> 00:00:04,000\n♪ la la ♪\n\n3\n00:00:05,000 --> 00:00:06,000\n<i>(softly) Hi</i>\n"))
	if len(s.from) != 1 || s.from[0] != 5000 {
		t.Fatalf("speech = %+v", s)
	}
}

func TestSubtitlesSkipOtherVideos(t *testing.T) {
	ctx := context.Background()
	offers := `{"subtitles":[]}`
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			io.WriteString(w, `{"id":"t","version":"1.0.0","name":"T","types":["movie"],"idPrefixes":["tt"],"resources":["subtitles"]}`)
		case "/other":
			w.Write(talk(2, "Outro"))
		case "/right":
			w.Write(talk(1, "Certo mesmo"))
		case "/few":
			io.WriteString(w, "1\n00:00:01,000 --> 00:15:02,000\nPouco\n")
		default:
			io.WriteString(w, strings.ReplaceAll(offers, "URL", srv.URL))
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	client := stremio.New("test")
	sup := &suppliers.Service{Store: st, Client: client}
	if _, err := sup.Add(ctx, srv.URL+"/manifest.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveSettings(ctx, st, Settings{SubtitleLangs: []string{"pt"}}); err != nil {
		t.Fatal(err)
	}
	im := New(Options{Store: st, Suppliers: sup, Client: client, LibraryDir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	read := 0
	im.SetReference(func(context.Context, *store.MediaFile) ([]byte, error) { read++; return talk(1, "Right"), nil })
	mf, err := st.UpsertMediaFile(ctx, &store.MediaFile{TitleType: "movie", TitleID: "tt1", Path: "A.mkv", Method: MethodCopy, DurationSec: 1200,
		AudioCodecs: []string{"aac"}, SubTracks: []store.SubTrack{{Stream: 2, Lang: "en", Text: true}}})
	if err != nil {
		t.Fatal(err)
	}
	offer := func(paths ...string) {
		var l []string
		for i, p := range paths {
			l = append(l, fmt.Sprintf(`{"id":"%d%s","lang":"por","url":"URL/%s"}`, i, p, p))
		}
		offers = `{"subtitles":[` + strings.Join(l, ",") + `]}`
	}
	find := func() SubtitleResult {
		t.Helper()
		res, err := im.Subtitles(ctx, mf.ID)
		if err != nil || len(res) != 1 {
			t.Fatalf("%+v, %v", res, err)
		}
		return res[0]
	}
	text := func() string { b, _ := os.ReadFile(filepath.Join(dir, "A.pt.srt")); return string(b) }

	if find(); read != 0 {
		t.Error("read the video though nothing was offered")
	}
	offer("other", "other")
	if r := find(); r.Status != "none" || r.Error == "" || text() != "" {
		t.Fatalf("only another video's: %+v", r)
	}
	offer("other", "few", "right")
	if r := find(); r.Status != "saved" || !strings.Contains(text(), "Certo mesmo") {
		t.Fatalf("the right one is last: %+v", r)
	}
	now, _ := st.GetMediaFile(ctx, mf.ID)
	if err := DeleteSubtitle(ctx, st, dir, &now.Subtitles[0]); err != nil {
		t.Fatal(err)
	}
	offer("other", "few")
	if r := find(); r.Status != "saved" || !strings.Contains(text(), "Pouco") {
		t.Fatalf("one that can't be told is better than none: %+v", r)
	}
}
