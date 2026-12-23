package api

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/reelyard/server/internal/importer"
)

func TestChangeAudio(t *testing.T) {
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " not installed")
		}
	}
	old := audioPoll
	audioPoll = 20 * time.Millisecond
	t.Cleanup(func() { audioPoll = old })
	var srv *Server
	e := newClientsServer(t, func(s *Server) { srv = s })
	mf := e.addFile("movie", "tt0000001", "Film", "Movies/a.mkv", 100)
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=320x240:duration=2:rate=5", "-f", "lavfi", "-i", "sine=duration=2",
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-c:v", "mpeg4", "-c:a", "mp2", "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=por",
		filepath.Join(e.lib, "Movies/a.mkv")).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make a test file here: %v %s", err, out)
	}
	p := fmt.Sprintf("/api/v1/files/%d/audio", mf.ID)
	hdr, _, _ := e.viewerDevice("tt0000001")
	if code, _ := e.app.do("GET", p, "", hdr...); code != 403 && code != 401 {
		t.Fatalf("a viewer's device: %d", code)
	}
	read := func() (langs []string, version, state string) {
		t.Helper()
		code, body := e.do("GET", p, "")
		if code != 200 {
			t.Fatalf("get: %d %v", code, body)
		}
		a := body["audio"].(map[string]any)
		for _, x := range a["tracks"].([]any) {
			langs = append(langs, x.(map[string]any)["lang"].(string))
		}
		if j, _ := body["job"].(map[string]any); j != nil {
			state = j["state"].(string)
		}
		return langs, a["version"].(string), state
	}
	wait := func(want string) {
		t.Helper()
		for i := 0; ; i++ {
			_, _, state := read()
			if state == want {
				return
			}
			if state == "failed" || i > 400 {
				t.Fatalf("job is %q, want %q", state, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	langs, version, _ := read()
	if fmt.Sprint(langs) != "[en pt]" {
		t.Fatalf("tracks: %v", langs)
	}
	for body, want := range map[string]int{
		`{"version":"x","keep":[1,0]}`:                409,
		`{"version":"` + version + `","keep":[]}`:     400,
		`{"version":"` + version + `","keep":[0,1]}`:  400,
		`{"version":"` + version + `","keep":[1,99]}`: 400,
	} {
		if code, _ := e.do("POST", p, body); code != want {
			t.Errorf("%s: %d, want %d", body, code, want)
		}
	}

	// Someone just read the file: the new one waits, and can be stopped.
	if r, _ := get(t, e.srv.URL+fmt.Sprintf("/api/v1/play/%d", mf.ID), hdr...); r.StatusCode != 200 {
		t.Fatalf("play: %d", r.StatusCode)
	}
	change := `{"version":"` + version + `","keep":[1,0]}`
	if code, body := e.do("POST", p, change); code != 202 {
		t.Fatalf("change: %d %v", code, body)
	}
	if code, _ := e.do("POST", p, change); code != 409 {
		t.Errorf("a second change meanwhile: %d", code)
	}
	wait("waiting")
	if code, body := e.do("DELETE", p, ""); code != 200 || body["job"] != nil {
		t.Fatalf("stop: %d %v", code, body)
	}
	if l, v, _ := read(); fmt.Sprint(l) != "[en pt]" || v != version {
		t.Fatalf("after stopping: %v", l)
	}

	// Nobody watches any more.
	srv.Readers = &importer.Readers{}
	if code, body := e.do("POST", p, change); code != 202 {
		t.Fatalf("change: %d %v", code, body)
	}
	wait("")
	if l, v, _ := read(); fmt.Sprint(l) != "[pt en]" || v == version {
		t.Fatalf("after the change: %v", l)
	}
	acts, _ := e.st.ListActivity(t.Context(), 5)
	if len(acts) == 0 || acts[0].Message != "Changed the audio of Film: Portuguese plays first" {
		t.Errorf("activity: %+v", acts)
	}
}
