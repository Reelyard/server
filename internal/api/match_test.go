package api

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/store"
)

// lines makes up 20 minutes of dialogue; the same seed talks at the same moments.
func lines(seed int64, words string, lateMs int) string {
	r := rand.New(rand.NewSource(seed))
	clock := func(t int) string {
		return fmt.Sprintf("%02d:%02d:%02d,%03d", t/3600000, t/60000%60, t/1000%60, t%1000)
	}
	var b strings.Builder
	for n, at := 1, 3000; at < 1200_000; n++ {
		long := 800 + r.Intn(3000)
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", n, clock(at+lateMs), clock(at+long+lateMs), words)
		at += long + 100 + r.Intn(1+r.Intn(9000))
	}
	return b.String()
}

func TestMatchSubtitles(t *testing.T) {
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " not installed")
		}
	}
	e := newClientsServer(t, func(s *Server) {
		s.Importer = importer.New(importer.Options{Store: s.Store, LibraryDir: s.Config.LibraryDir, Log: s.Log})
	})
	tmp := t.TempDir()
	eps := map[int]*store.MediaFile{}
	// Episode n talks like seed n, in English inside the video; episode 6 has nothing inside.
	for n := 1; n <= 7; n++ {
		rel := fmt.Sprintf("TV/S01E%02d.mkv", n)
		mf := e.addFile("series", fmt.Sprintf("tt0000009:1:%d", n), "Show", rel, 100)
		srt := filepath.Join(tmp, "a.srt")
		os.WriteFile(srt, []byte(lines(int64(n), "Hello", 0)), 0o644)
		args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "color=size=64x64:duration=1200:rate=1", "-i", srt, "-map", "0:v", "-c:v", "mpeg4"}
		if n != 6 {
			args = append(args, "-map", "1:0", "-c:s", "srt", "-metadata:s:s:0", "language=eng")
		}
		if out, err := exec.Command("ffmpeg", append(args, filepath.Join(e.lib, rel))...).CombinedOutput(); err != nil {
			t.Skipf("ffmpeg can't make a test file here: %v %s", err, out)
		}
		eps[n] = mf
	}
	save := func(n int, text, source string) {
		t.Helper()
		if err := importer.SaveSubtitle(t.Context(), e.st, e.lib, eps[n], "pt", []byte(text), source, "x"); err != nil {
			t.Fatal(err)
		}
	}
	read := func(n int) string {
		b, _ := os.ReadFile(filepath.Join(e.lib, fmt.Sprintf("TV/S01E%02d.pt.srt", n)))
		return string(b)
	}
	save(1, lines(2, "Dois", 0), "T")                  // 1 and 2 are swapped
	save(2, lines(1, "Um", 0), "T")                    //
	save(3, lines(4, "Quatro", 0), "T")                // 4 has none
	save(4, lines(99, "Fora", 0), "T")                 // of no episode here, and in the way of that
	save(5, lines(5, "Cinco", 2000), "T")              // late
	save(6, lines(98, "Quem sabe", 0), "T")            // can't be compared
	save(7, lines(3, "Meu", 0), importer.SourceUpload) // wrong, but the user's

	const p = "/api/v1/library/check"
	type view struct{ Match matchRun }
	call := func(method, path, body string, want int) (v view) {
		t.Helper()
		code, out := e.do(method, p+path, body)
		if code != want {
			t.Fatalf("%s %s: %d %v", method, path, code, out)
		}
		raw, _ := json.Marshal(out)
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	hdr, _, _ := e.viewerDevice("tt0000009")
	for _, path := range []string{"/match", "/match/repair"} {
		if code, _ := e.app.do("POST", p+path, `{"ids":[1]}`, hdr...); code != 401 && code != 403 {
			t.Fatalf("a viewer's device may POST %s: %d", path, code)
		}
	}
	compare := func() matchRun {
		t.Helper()
		call("POST", "/match", "", 202)
		for range 300 {
			if v := call("GET", "", "", 200); !v.Match.Running {
				return v.Match
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("still comparing")
		return matchRun{}
	}
	m := compare()
	got := map[string]string{}
	ids := []int64{}
	for _, r := range m.Rows {
		got[r.TitleID[len("tt0000009:1:"):]] = strings.TrimSpace(r.State + " " + r.To)
		ids = append(ids, r.ID)
	}
	want := map[string]string{"1": "move tt0000009:1:2", "2": "move tt0000009:1:1", "3": "move tt0000009:1:4", "4": "remove", "5": "retime", "7": "own"}
	if fmt.Sprint(got) != fmt.Sprint(want) || m.Blind != 1 || m.Done != m.Total || m.Done != 7 {
		t.Fatalf("compared: %v, want %v; %+v", got, want, m)
	}

	// Episode 6 can't be compared, but what it has clearly is another's.
	save(6, lines(5, "Quem sabe", 0), "T")
	m = compare()
	if i := slices.IndexFunc(m.Rows, func(r matchRow) bool { return r.TitleID == "tt0000009:1:6" }); i < 0 || m.Rows[i].State != "remove" || !m.Rows[i].Known || m.Blind != 0 {
		t.Fatalf("one of another episode, on a video without subtitles: %+v", m)
	}
	save(6, lines(98, "Quem sabe", 0), "T")
	m = compare()

	// Only one of a pair can't move: its place is taken.
	body := func(ids ...int64) string { b, _ := json.Marshal(map[string]any{"ids": ids}); return string(b) }
	one := m.Rows[0]
	if v := call("POST", "/match/repair", body(one.ID), 200); len(v.Match.Rows) != len(m.Rows) || v.Match.Error == "" {
		t.Fatalf("half a swap: %+v", v.Match)
	}
	if !strings.Contains(read(1), "Dois") || !strings.Contains(read(2), "Um") {
		t.Fatal("half a swap changed something")
	}

	v := call("POST", "/match/repair", body(ids...), 200)
	if len(v.Match.Rows) != 1 || v.Match.Rows[0].State != "own" || v.Match.Error != "" {
		t.Fatalf("after the repair: %+v", v.Match)
	}
	for n, w := range map[int]string{1: "Um", 2: "Dois", 3: "", 4: "Quatro", 5: "Cinco", 6: "Quem sabe", 7: "Meu"} {
		if s := read(n); w == "" && s != "" || !strings.Contains(s, w) {
			t.Errorf("episode %d has %.60q, want %q", n, s, w)
		}
	}
	for n, count := range map[int]int{1: 1, 2: 1, 3: 0, 4: 1, 5: 1} {
		if mf, _ := e.st.GetMediaFile(t.Context(), eps[n].ID); len(mf.Subtitles) != count {
			t.Errorf("episode %d: %+v", n, mf.Subtitles)
		}
	}
	if m := compare(); len(m.Rows) != 1 || m.Right != 4 {
		t.Fatalf("compared again: %+v", m)
	}

	// A subtitle changed since is left alone.
	save(1, lines(2, "Dois", 0), "T")
	m = compare()
	save(1, lines(1, "Novo", 0), "T")
	if v := call("POST", "/match/repair", body(m.Rows[0].ID), 200); v.Match.Error == "" || !strings.Contains(read(1), "Novo") {
		t.Fatalf("a changed one: %+v", v.Match)
	}
}
