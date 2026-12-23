package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reelyard/server/internal/store"
)

const testSRT = "1\n00:00:01,000 --> 00:00:01,400\nHello there\n\n2\n00:00:01,500 --> 00:00:01,900\n<i>Goodbye</i>\n\n"

// videoWithSubs writes a short video with English, forced English and Portuguese text inside.
func (e *clientsEnv) videoWithSubs(rel string) {
	e.t.Helper()
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			e.t.Skip(b + " not installed")
		}
	}
	dir, p := e.t.TempDir(), filepath.Join(e.lib, filepath.FromSlash(rel))
	args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=320x240:duration=2:rate=5"}
	for i, text := range []string{"Hello there", "A sign", "Olá"} {
		s := filepath.Join(dir, fmt.Sprint(i, ".srt"))
		if err := os.WriteFile(s, []byte(strings.Replace(testSRT, "Hello there", text, 1)), 0o644); err != nil {
			e.t.Fatal(err)
		}
		args = append(args, "-i", s)
	}
	args = append(args, "-map", "0:v", "-map", "1", "-map", "2", "-map", "3", "-c:v", "mpeg4", "-c:s", "srt", "-c:s:2", "ass",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:1", "language=eng", "-disposition:s:1", "forced", "-metadata:s:s:2", "language=por", p)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		e.t.Skipf("ffmpeg can't make a test file here: %v %s", err, out)
	}
}

func TestBuiltInSubtitles(t *testing.T) {
	e := newClientsServer(t)
	mf := e.addFile("movie", "tt0000001", "Allowed", "Movies/a.mkv", 100)
	hidden := e.addFile("movie", "tt0000002", "Hidden", "Movies/b.mkv", 100)
	e.videoWithSubs(mf.Path)
	hdr, _, _ := e.viewerDevice("tt0000001")

	code, body := e.app.do("POST", fmt.Sprintf("/api/v1/library/%d/play", mf.ID), "", hdr...)
	subs, _ := body["subtitles"].([]any)
	if code != 200 || len(subs) != 3 {
		t.Fatalf("play: %d %v", code, body)
	}
	want := []struct{ lang, name, line string }{{"en", "English", "Hello there"}, {"en", "English (forced)", "A sign"}, {"pt", "Portuguese", "Olá"}}
	for i, w := range want {
		s := subs[i].(map[string]any)
		if s["lang"] != w.lang || s["name"] != w.name || s["builtIn"] != true || s["id"].(float64) >= 0 {
			t.Errorf("subtitle %d: %v", i, s)
		}
		r, vtt := get(t, e.srv.URL+s["url"].(string)) // the link alone, as a player opens it
		if r.StatusCode != 200 || !strings.HasPrefix(vtt, "WEBVTT") || !strings.Contains(vtt, "00:00:01.000 --> 00:00:01.400\n") || !strings.Contains(vtt, w.line) || strings.Contains(vtt, `{\`) {
			t.Errorf("%s: %d %q", w.name, r.StatusCode, vtt)
		}
	}
	link := subs[0].(map[string]any)["url"].(string)
	for path, status := range map[string]int{
		strings.Replace(link, "/tracks/1", "/tracks/0", 1):                                     404, // the video stream
		strings.Replace(link, "/tracks/1", "/tracks/..%2f1", 1):                                404,
		strings.Replace(link, fmt.Sprint("/", mf.ID, "/"), fmt.Sprint("/", hidden.ID, "/"), 1): 403,
		fmt.Sprintf("/api/v1/files/%d/tracks/1", mf.ID):                                        401,
		strings.Replace(link, "sig=", "sig=0", 1):                                              403,
	} {
		if r, _ := get(t, e.srv.URL+path); r.StatusCode != status {
			t.Errorf("%s: %d, want %d", path, r.StatusCode, status)
		}
	}
	if r, _ := get(t, fmt.Sprintf("%s/api/v1/files/%d/tracks/1", e.srv.URL, hidden.ID), hdr...); r.StatusCode != 404 {
		t.Errorf("hidden title: %d", r.StatusCode)
	}
	// Kept, so the video isn't read again.
	kept, _ := filepath.Glob(filepath.Join(filepath.Dir(e.lib), "cache", "subtitles", "*", "*.srt"))
	if len(kept) != 3 {
		t.Errorf("kept %v", kept)
	}
}

func TestChangeSavedSubtitles(t *testing.T) {
	e := newClientsServer(t)
	mf := e.addFile("movie", "tt0000001", "Film", "Movies/a.mkv", 100)
	file := filepath.Join(e.lib, "Movies", "a.pt-BR.srt")
	base := fmt.Sprintf("/api/v1/files/%d/subtitles", mf.ID)
	saved := func() []store.SubtitleFile {
		t.Helper()
		m, err := e.st.GetMediaFile(context.Background(), mf.ID)
		if err != nil {
			t.Fatal(err)
		}
		return m.Subtitles
	}
	text := func() string { b, _ := os.ReadFile(file); return string(b) }

	if code, _ := e.do("POST", base+"/upload?lang=pt-BR", "not a subtitle"); code != 422 || len(saved()) != 0 {
		t.Fatalf("upload junk: %d", code)
	}
	if code, _ := e.do("POST", base+"/upload", testSRT); code != 400 {
		t.Fatalf("upload without a language: %d", code)
	}
	code, body := e.do("POST", base+"/upload?lang=pt-BR", testSRT)
	first, _ := body["firstLine"].(map[string]any)
	if code != 200 || first["at"] != 1.0 || first["text"] != "Hello there" || text() != testSRT || len(saved()) != 1 {
		t.Fatalf("upload: %d %v %q", code, body, text())
	}
	sub := fmt.Sprint(base, "/", saved()[0].ID)

	if code, _ := e.do("PUT", sub, `{"shiftMs":2500}`); code != 200 || !strings.Contains(text(), "00:00:03,500 --> 00:00:03,900") || saved()[0].ShiftMs != 2500 {
		t.Fatalf("later: %d %q", code, text())
	}
	// Far enough back to lose the first line...
	if code, _ := e.do("PUT", sub, `{"shiftMs":-1450}`); code != 200 || strings.Contains(text(), "Hello") || !strings.Contains(text(), "00:00:00,050 --> 00:00:00,450\n<i>Goodbye") {
		t.Fatalf("earlier: %d %q", code, text())
	}
	// ...which comes back with the original timing.
	if code, _ := e.do("PUT", sub, `{"shiftMs":0}`); code != 200 || text() != testSRT || saved()[0].ShiftMs != 0 {
		t.Fatalf("back: %d %q", code, text())
	}
	for _, b := range []string{`{}`, `{"shiftMs":99999999}`} {
		if code, _ := e.do("PUT", sub, b); code != 400 {
			t.Errorf("PUT %s: %d", b, code)
		}
	}
	if code, _ := e.do("PUT", sub, `{"shiftMs":-5000}`); code != 422 || text() != testSRT {
		t.Errorf("before the start: %d", code)
	}

	// A new one replaces it, and starts from its own timing.
	e.do("PUT", sub, `{"shiftMs":1000}`)
	if code, _ := e.do("POST", base+"/upload?lang=pt-BR", strings.ReplaceAll(testSRT, "Hello", "Hi")); code != 200 || len(saved()) != 1 || saved()[0].ShiftMs != 0 || !strings.Contains(text(), "Hi there") {
		t.Fatalf("replace: %d %+v", code, saved())
	}

	other := e.addFile("movie", "tt0000002", "Other", "Movies/b.mkv", 100)
	if code, _ := e.do("DELETE", fmt.Sprintf("/api/v1/files/%d/subtitles/%d", other.ID, saved()[0].ID), ""); code != 404 {
		t.Fatalf("delete through another file: %d", code)
	}
	if code, _ := e.do("DELETE", sub, ""); code != 200 || len(saved()) != 0 {
		t.Fatalf("delete: %d", code)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("file still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.lib, "Movies", "a.mkv")); err != nil {
		t.Fatal(err)
	}
	r, err := http.Post(e.srv.URL+base+"/upload?lang=en", "text/plain", strings.NewReader(testSRT))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, r.Body)
	r.Body.Close()
	if r.StatusCode != 401 {
		t.Fatalf("upload signed out: %d", r.StatusCode)
	}
}
