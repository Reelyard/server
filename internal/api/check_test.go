package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/store"
	"github.com/reelyard/server/internal/stremio"
	"github.com/reelyard/server/internal/suppliers"
)

func TestLibraryCheck(t *testing.T) {
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " not installed")
		}
	}
	oldPoll, oldPause := audioPoll, subtitlePause
	audioPoll, subtitlePause = 20*time.Millisecond, 0
	t.Cleanup(func() { audioPoll, subtitlePause = oldPoll, oldPause })

	// A subtitle addon that knows the first film only, and can be down.
	var down atomic.Bool
	var asked atomic.Int32
	var addon *httptest.Server
	addon = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/manifest.json":
			io.WriteString(w, `{"id":"t.subs","version":"1.0.0","name":"Test Subs","types":["movie"],"idPrefixes":["tt"],"resources":["subtitles"]}`)
		case p == "/en.srt":
			io.WriteString(w, "1\n00:00:01,000 --> 00:00:02,000\nHello\n")
		case down.Load():
			asked.Add(1)
			http.Error(w, "busy", http.StatusTooManyRequests)
		case strings.Contains(p, "tt0000001"):
			json.NewEncoder(w).Encode(map[string]any{"subtitles": []map[string]string{{"id": "1", "lang": "eng", "url": addon.URL + "/en.srt"}}})
		default:
			io.WriteString(w, `{"subtitles":[]}`)
		}
	}))
	t.Cleanup(addon.Close)

	var srv *Server
	e := newClientsServer(t, func(s *Server) {
		srv = s
		sc := stremio.New("test")
		sup := &suppliers.Service{Store: s.Store, Client: sc}
		s.Importer = importer.New(importer.Options{Store: s.Store, Suppliers: sup, Client: sc, LibraryDir: s.Config.LibraryDir, Log: s.Log,
			AudioLangsFor: func(_ context.Context, id string) ([]string, bool) { return []string{"fr"}, id == "tt0000004" }})
	})
	if _, err := importer.SaveSettings(t.Context(), e.st, importer.Settings{SubtitleLangs: []string{"en"}}); err != nil {
		t.Fatal(err)
	}
	video := func(n int, langs ...string) int64 {
		t.Helper()
		rel := fmt.Sprintf("Movies/%d.mkv", n)
		mf := e.addFile("movie", fmt.Sprintf("tt000000%d", n), fmt.Sprintf("Film %d", n), rel, 100)
		args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=320x240:duration=2:rate=5", "-f", "lavfi", "-i", "sine=duration=2", "-map", "0:v"}
		for range langs {
			args = append(args, "-map", "1:a")
		}
		for i, l := range langs {
			args = append(args, fmt.Sprintf("-metadata:s:a:%d", i), "language="+l)
		}
		if out, err := exec.Command("ffmpeg", append(args, "-c:v", "mpeg4", "-c:a", "mp2", filepath.Join(e.lib, rel))...).CombinedOutput(); err != nil {
			t.Skipf("ffmpeg can't make a test file here: %v %s", err, out)
		}
		return mf.ID
	}
	a, b, c, d := video(1, "eng", "por"), video(2, "por", "eng"), video(3, "eng"), video(4, "eng", "fre")
	gone := e.addFile("movie", "tt0000005", "Film 5", "Movies/5.mkv", -1).ID
	// Someone's own subtitle counts, and stays.
	own := filepath.Join(e.lib, "Movies/3.en.srt")
	os.WriteFile(own, []byte("mine"), 0o644)

	const p = "/api/v1/library/check"
	hdr, _, _ := e.viewerDevice("tt0000001")
	if code, _ := e.app.do("GET", p, "", hdr...); code != 403 && code != 401 {
		t.Fatalf("a viewer's device: %d", code)
	}
	type view struct {
		Scan struct {
			Running bool
			Done    int
		}
		Rows      []checkRow
		Subtitles subtitleRun
	}
	call := func(method, path, body string, want int) (v view, rows map[int64]checkRow) {
		t.Helper()
		code, out := e.do(method, p+path+"?audio=pt", body)
		if code != want {
			t.Fatalf("%s %s: %d %v", method, path, code, out)
		}
		raw, _ := json.Marshal(out)
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		rows = map[int64]checkRow{}
		for _, r := range v.Rows {
			rows[r.ID] = r
		}
		return v, rows
	}
	until := func(what string, ok func(view, map[int64]checkRow) bool) (view, map[int64]checkRow) {
		t.Helper()
		for range 500 {
			if v, rows := call("GET", "", "", 200); ok(v, rows) {
				return v, rows
			}
			time.Sleep(20 * time.Millisecond)
		}
		v, _ := call("GET", "", "", 200)
		t.Fatalf("never %s: %+v", what, v)
		return view{}, nil
	}

	call("POST", "", "", 202)
	v, rows := until("scanned", func(v view, _ map[int64]checkRow) bool { return !v.Scan.Running })
	if v.Scan.Done != 5 || len(rows) != 5 {
		t.Fatalf("scan: %+v", v)
	}
	if r := rows[a]; r.PlayFirst != "pt" || r.NoAudio != "" || !slices.Equal(r.Subtitles, []string{"en"}) {
		t.Errorf("en+pt: %+v", r)
	}
	if r := rows[b]; r.PlayFirst != "" || r.NoAudio != "" {
		t.Errorf("pt+en: %+v", r)
	}
	if r := rows[c]; r.PlayFirst != "" || r.NoAudio != "pt" || len(r.Subtitles) != 0 {
		t.Errorf("en only: %+v", r)
	}
	if r := rows[d]; r.PlayFirst != "fr" || r.NoAudio != "" {
		t.Errorf("its profile wants French: %+v", r)
	}
	if rows[gone].Problem == "" {
		t.Error("a missing file isn't mentioned")
	}

	// A linked file whose download is still there takes extra room once changed.
	if rows[a].Shared {
		t.Error("a file without a download counts as shared")
	}
	dl, err := e.st.CreateDownload(t.Context(), store.NewDownload{InfoHash: strings.Repeat("a", 40), Name: "Film 1"})
	if err != nil {
		t.Fatal(err)
	}
	mf, _ := e.st.GetMediaFile(t.Context(), a)
	mf.DownloadID, mf.Method = &dl.ID, importer.MethodHardlink
	if _, err := e.st.UpsertMediaFile(t.Context(), mf); err != nil {
		t.Fatal(err)
	}
	if _, rows = call("GET", "", "", 200); !rows[a].Shared {
		t.Errorf("a file still kept for sharing: %+v", rows[a])
	}

	// Audio: a watched one waits without holding up the others.
	defer srv.Readers.Start("Movies/1.mkv")()
	call("POST", "/audio", `{"ids":[]}`, 400)
	call("POST", "/audio", fmt.Sprintf(`{"ids":[%d,%d,%d,999]}`, a, b, d), 202)
	_, rows = until("reordered", func(_ view, r map[int64]checkRow) bool {
		return r[d].PlayFirst == "" && r[d].Job == nil && r[b].Job == nil
	})
	if rows[a].PlayFirst != "pt" || rows[a].Job["state"] != "queued" {
		t.Errorf("the watched one: %+v", rows[a])
	}
	if _, rows = call("DELETE", "/audio", "", 200); rows[a].Job != nil {
		t.Errorf("still queued after stopping: %+v", rows[a])
	}
	srv.Readers = &importer.Readers{}
	call("POST", "/audio", fmt.Sprintf(`{"ids":[%d]}`, a), 202)
	until("reordered", func(_ view, r map[int64]checkRow) bool { return r[a].PlayFirst == "" && r[a].Job == nil })
	if info, err := importer.ReadAudio(t.Context(), filepath.Join(e.lib, "Movies/1.mkv")); err != nil || info.Tracks[0].Lang != "pt" || len(info.Tracks) != 2 {
		t.Errorf("the file: %+v %v", info, err)
	}

	// Subtitles.
	ids := fmt.Sprintf(`{"ids":[%d,%d,%d]}`, a, b, c)
	call("POST", "/subtitles", ids, 422) // nobody to ask
	if _, err := (&suppliers.Service{Store: e.st, Client: stremio.New("test")}).Add(t.Context(), addon.URL+"/manifest.json"); err != nil {
		t.Fatal(err)
	}
	call("POST", "/subtitles", ids, 202)
	v, rows = until("searched", func(v view, _ map[int64]checkRow) bool { return !v.Subtitles.Running })
	if s := v.Subtitles; s.Done != 3 || s.Saved != 1 || s.None != 1 || s.Failed != 0 {
		t.Errorf("run: %+v", s)
	}
	if len(rows[a].Subtitles) != 0 || rows[b].LastSearch != "none" {
		t.Errorf("after the search: %+v %+v", rows[a], rows[b])
	}
	if x, _ := os.ReadFile(own); string(x) != "mine" {
		t.Errorf("someone's own subtitle was replaced: %q", x)
	}
	if acts, _ := e.st.ListActivity(t.Context(), 1); len(acts) == 0 || acts[0].Message != "Looked for missing subtitles in 3 of 3 files: found some for 1, none for 1" {
		t.Errorf("activity: %+v", acts)
	}

	// Suppliers that never have anything don't matter while another answers.
	for i, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		useless := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/manifest.json" {
				http.Error(w, "no", status)
				return
			}
			fmt.Fprintf(w, `{"id":"t.useless%d","version":"1.0.0","name":"Useless %d","types":["movie"],"idPrefixes":["tt"],"resources":["subtitles"]}`, i, i)
		}))
		t.Cleanup(useless.Close)
		if _, err := (&suppliers.Service{Store: e.st, Client: stremio.New("test")}).Add(t.Context(), useless.URL+"/manifest.json"); err != nil {
			t.Fatal(err)
		}
	}

	// A supplier that stops answering isn't asked over and over.
	down.Store(true)
	list := []string{}
	for i := range 8 {
		mf := e.addFile("movie", fmt.Sprintf("tt000001%d", i), "More", fmt.Sprintf("Movies/more%d.mkv", i), 100)
		list = append(list, fmt.Sprint(mf.ID))
	}
	call("POST", "/subtitles", `{"ids":[`+strings.Join(list, ",")+`]}`, 202)
	v, _ = until("given up", func(v view, _ map[int64]checkRow) bool { return !v.Subtitles.Running })
	if s := v.Subtitles; s.Failed != subtitleGiveUp || s.Error == "" {
		t.Errorf("run with the supplier down: %+v (asked %d times)", s, asked.Load())
	}
	down.Store(false)
	call("POST", "/subtitles", `{"ids":[`+strings.Join(list, ",")+`]}`, 202)
	v, _ = until("searched", func(v view, _ map[int64]checkRow) bool { return !v.Subtitles.Running })
	if s := v.Subtitles; s.None != len(list) || s.Failed != 0 || s.Error != "" {
		t.Errorf("run with one good supplier: %+v", s)
	}
}
