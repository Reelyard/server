package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/reelyard/server/internal/auth"
	"github.com/reelyard/server/internal/config"
	"github.com/reelyard/server/internal/music"
	"github.com/reelyard/server/internal/store"
)

func TestMusicAPI(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := config.Defaults(false)
	cfg.DataDir, cfg.LibraryDir, cfg.DownloadDir = dir, filepath.Join(dir, "lib"), filepath.Join(dir, "dl")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{Store: st, Auth: auth.New(st), Config: &cfg, Log: log,
		Music: music.New(music.Options{Store: st, Log: log, LibraryDir: cfg.LibraryDir, ImportDir: cfg.MusicImport()})}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := &client{t: t, srv: srv, c: &http.Client{Jar: jar}}

	if code, _ := c.do("GET", "/api/v1/music", ""); code != 401 {
		t.Fatalf("signed out: %d", code)
	}
	c.do("POST", "/api/v1/setup", `{"username":"admin","password":"long enough pw"}`)

	album := filepath.Join(cfg.LibraryDir, "Music", "A", "B")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(album, "cover.jpg"), []byte("pic"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveMusicAlbum(context.Background(), &store.MusicAlbum{Dir: "Music/A/B", Artist: "A", Title: "B", Cover: "Music/A/B/cover.jpg"},
		[]store.MusicTrack{{Path: "Music/A/B/1.mp3", Title: "One", Artist: "A", DurationSec: 60, Size: 5}}); err != nil {
		t.Fatal(err)
	}
	code, body := c.do("GET", "/api/v1/music", "")
	if code != 200 || len(body["albums"].([]any)) != 1 || body["status"].(map[string]any)["importDir"] != filepath.Join(dir, "dl", "music-import") {
		t.Fatalf("%d %v", code, body)
	}
	if code, body := c.do("GET", "/api/v1/music/albums/1", ""); code != 200 || len(body["tracks"].([]any)) != 1 {
		t.Fatalf("%d %v", code, body)
	}
	resp, err := c.c.Get(srv.URL + "/api/v1/music/albums/1/cover")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "pic" || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("cover: %q %s", b, resp.Header.Get("Content-Type"))
	}

	for _, x := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/v1/music/albums/9", "", 404},
		{"PUT", "/api/v1/music/uploads/abcdefgh?path=B%2F1.mp3", "song", 204},
		{"PUT", "/api/v1/music/uploads/abcdefgh?path=..%2F1.mp3", "song", 400},
		{"PUT", "/api/v1/music/uploads/abcdefgh?path=1.exe", "song", 400},
		{"POST", "/api/v1/music/uploads/abcdefgh", "", 202},
		{"POST", "/api/v1/music/uploads/abcdefgh", "", 404},
		{"POST", "/api/v1/music/torrents", `{"magnet":"https://example.com"}`, 400},
		{"POST", "/api/v1/music/archive", `{"id":"../x","format":"flac"}`, 400},
		{"POST", "/api/v1/music/archive", `{"id":"x","format":"exe"}`, 400},
		{"GET", "/api/v1/music/archive?q=", "", 200},
		{"DELETE", "/api/v1/music/archive/nothing", "", 204},
		{"POST", "/api/v1/music/import", `{"folder":"upload-abcdefgh/B","artist":"A","album":"B","year":1999}`, 202},
		{"POST", "/api/v1/music/import", `{"folder":"upload-abcdefgh/B","artist":" ","album":"B"}`, 400},
		{"POST", "/api/v1/music/import", `{"folder":"../lib","artist":"A","album":"B"}`, 404},
		{"PUT", "/api/v1/settings/music", `{"lookup":false}`, 200},
	} {
		if code, body := c.do(x.method, x.path, x.body); code != x.want {
			t.Errorf("%s %s: %d %v, want %d", x.method, x.path, code, body, x.want)
		}
	}
	if music.LoadSettings(context.Background(), st).Lookup {
		t.Error("the setting wasn't saved")
	}
	if b, err := os.ReadFile(filepath.Join(cfg.MusicImport(), "upload-abcdefgh", "B", "1.mp3")); err != nil || string(b) != "song" {
		t.Errorf("%q %v", b, err)
	}
}
