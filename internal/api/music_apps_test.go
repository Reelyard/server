package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reelyard/server/internal/store"
)

func TestMusicForApps(t *testing.T) {
	e := newClientsServer(t)
	ctx := context.Background()
	hdr := []string{"Authorization", "Bearer " + e.pair("TV")}
	app := func(p string) (int, map[string]any) { t.Helper(); return e.app.do("GET", p, "", hdr...) }

	if code, _ := e.app.do("GET", "/api/v1/library/music", ""); code != 401 {
		t.Fatalf("signed out: %d", code)
	}
	if code, b := app("/api/v1/library/music"); code != 200 || len(b["albums"].([]any)) != 0 {
		t.Fatalf("no music: %d %v", code, b)
	}

	dir := filepath.Join(e.lib, "Music", "A", "B")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"cover.jpg": "pic", "1.flac": "0123456789"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.lib), "outside.mp3"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SaveMusicAlbum(ctx, &store.MusicAlbum{Dir: "Music/A/B", Artist: "A", Title: "B", Cover: "Music/A/B/cover.jpg"}, []store.MusicTrack{
		{Path: "Music/A/B/1.flac", Title: "One", Artist: "A", Track: 1, DurationSec: 60, Codec: "flac"},
		{Path: "../outside.mp3", Title: "Two", Artist: "A", Track: 2},
		{Path: "Music/A/B/gone.mp3", Title: "Three", Artist: "A", Track: 3},
	}); err != nil {
		t.Fatal(err)
	}

	_, b := app("/api/v1/library/music")
	album := b["albums"].([]any)[0].(map[string]any)
	if album["title"] != "B" || album["tracks"] != float64(3) || album["dir"] != nil {
		t.Fatalf("album: %v", album)
	}
	cover := album["cover"].(string)
	if r, got := get(t, e.srv.URL+cover); r.StatusCode != 200 || got != "pic" || r.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("cover: %d %q", r.StatusCode, got)
	}
	if r, _ := get(t, e.srv.URL+tamper(cover)); r.StatusCode != 403 {
		t.Fatalf("cover with a bad signature: %d", r.StatusCode)
	}
	if r, _ := get(t, e.srv.URL+strings.Replace(cover, "/1/", "/2/", 1)); r.StatusCode != 403 {
		t.Fatalf("cover signature for another album: %d", r.StatusCode)
	}

	path := fmt.Sprintf("/api/v1/library/music/%v", album["id"])
	code, b := app(path)
	if code != 200 || len(b["tracks"].([]any)) != 3 {
		t.Fatalf("songs: %d %v", code, b)
	}
	song := func(i int) string { return b["tracks"].([]any)[i].(map[string]any)["url"].(string) }
	r, got := get(t, e.srv.URL+song(0), "Range", "bytes=2-4")
	if r.StatusCode != 206 || got != "234" || r.Header.Get("Content-Type") != "audio/flac" {
		t.Fatalf("range: %d %q %v", r.StatusCode, got, r.Header)
	}
	for url, want := range map[string]int{
		tamper(song(0)): 403, strings.Replace(song(0), "/1?", "/2?", 1): 403,
		// A song's link opens no video, and the other way round.
		strings.Replace(song(0), "/play/music/", "/play/", 1): 403,
		song(1): 410, song(2): 410, "/api/v1/play/music/1": 401,
	} {
		if r, _ := get(t, e.srv.URL+url); r.StatusCode != want {
			t.Errorf("%s: %d, want %d", url, r.StatusCode, want)
		}
	}
	// Converting needs ffmpeg, which this server has none of, and FLAC is all there is.
	for as, want := range map[string]int{"flac": 501, "mp3": 400} {
		if r, _ := get(t, e.srv.URL+song(0)+"&as="+as); r.StatusCode != want {
			t.Errorf("as=%s: %d, want %d", as, r.StatusCode, want)
		}
	}
	if code, _ := app("/api/v1/library/music/99"); code != 404 {
		t.Errorf("no such album: %d", code)
	}
}

// A viewer given some titles sees those and no music; one given everything sees it all.
func TestMusicForViewers(t *testing.T) {
	e := newClientsServer(t)
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(e.lib, "Music"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.lib, "Music", "1.mp3"), []byte("song"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SaveMusicAlbum(ctx, &store.MusicAlbum{Dir: "Music", Artist: "A", Title: "B"}, []store.MusicTrack{{Path: "Music/1.mp3", Title: "One"}}); err != nil {
		t.Fatal(err)
	}
	hdr, _, vid := e.viewerDevice("tt0000001")
	check := func(albums, album, song int) {
		t.Helper()
		code, b := e.app.do("GET", "/api/v1/library/music", "", hdr...)
		if code != 200 || len(b["albums"].([]any)) != albums {
			t.Errorf("albums: %d %v, want %d", code, b, albums)
		}
		if code, _ := e.app.do("GET", "/api/v1/library/music/1", "", hdr...); code != album {
			t.Errorf("album: %d, want %d", code, album)
		}
		if r, _ := get(t, e.srv.URL+"/api/v1/play/music/1", hdr...); r.StatusCode != song {
			t.Errorf("song: %d, want %d", r.StatusCode, song)
		}
	}
	check(0, 404, 404)
	if _, err := e.st.DB.ExecContext(ctx, `UPDATE viewers SET all_titles = 1 WHERE user_id = ?`, vid); err != nil {
		t.Fatal(err)
	}
	check(1, 200, 200)
}
