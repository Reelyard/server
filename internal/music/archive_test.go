package music

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestArchiveQuery(t *testing.T) {
	if q := archiveQuery(` "): `); q != "" {
		t.Error(q)
	}
	q := archiveQuery(`Dead") OR 1977`)
	for _, want := range []string{`title:"dead" OR creator:"dead"`, `title:"or"`, "OR year:1977)", "NOT access-restricted-item:true"} {
		if !strings.Contains(q, want) {
			t.Errorf("%s misses %s", q, want)
		}
	}
}

func TestArchiveKind(t *testing.T) {
	for _, x := range []struct {
		in, want string
	}{
		{`{"collection":["GratefulDead","etree"]}`, "concert"},
		{`{"collection":["etree","stream_only"]}`, ""},
		{`{"collection":"etree","access-restricted-item":"true"}`, ""},
		{`{"collection":["netlabels"]}`, "netlabel"},
		{`{"collection":["opensource_audio"]}`, ""},
		{`{"collection":["78rpm"],"date":"1918-01-01T00:00:00Z"}`, "record"},
		{`{"collection":["78rpm"],"date":"1950"}`, ""},
		{`{"collection":["78rpm"]}`, ""},
	} {
		var a archiveInfo
		if err := json.Unmarshal([]byte(x.in), &a); err != nil {
			t.Fatal(err)
		}
		if got := a.kind(); got != x.want {
			t.Errorf("%s: %q, want %q", x.in, got, x.want)
		}
	}
}

func TestArchiveAlbumName(t *testing.T) {
	for _, x := range [][3]string{
		{"Grateful Dead", "Grateful Dead Live at Barton Hall", "Live at Barton Hall"},
		{"Cling", "[DADA116] Cling - Luna C", "Luna C"},
		{"Smashing Pumpkins", "Smashing Pumpkins", "Smashing Pumpkins"},
		{"Air", "Airport", "Airport"},
		{"", "[untitled]", "[untitled]"},
	} {
		a := archiveInfo{Creator: texts{x[0]}, Title: texts{x[1]}}
		if got := a.album(); got != x[2] {
			t.Errorf("%q: %q, want %q", x[1], got, x[2])
		}
	}
}

func TestPickSongs(t *testing.T) {
	names := func(format string, files ...archiveFile) string {
		var out []string
		for _, w := range pickSongs(files, format) {
			out = append(out, w.as)
		}
		return strings.Join(out, "|")
	}
	// Discs come from the file names; titles of a derived MP3 from its original.
	files := []archiveFile{
		{Name: "x1977d1t01.flac", Format: "Flac", Title: texts{"One"}, Track: texts{"1"}},
		{Name: "x1977d2t01.flac", Format: "Flac", Title: texts{"Two/Three"}, Track: texts{"1"}},
		{Name: "x1977d1t01.mp3", Format: "VBR MP3", Original: texts{"x1977d1t01.flac"}},
		{Name: "x1977d2t01.mp3", Format: "VBR MP3", Original: texts{"x1977d2t01.flac"}},
		{Name: "x1977d1t01_64kb.mp3", Format: "64Kbps MP3", Original: texts{"x1977d1t01.flac"}},
	}
	if got := names(FormatFLAC, files...); got != "1-01 - One.flac|2-01 - Two Three.flac" {
		t.Error(got)
	}
	if got := names(FormatMP3, files...); got != "1-01 - One.mp3|2-01 - Two Three.mp3" {
		t.Error(got)
	}
	// Repeated track numbers aren't used.
	if got := names(FormatMP3, archiveFile{Name: "b.mp3", Format: "VBR MP3", Track: texts{"1"}}, archiveFile{Name: "a.mp3", Format: "VBR MP3", Track: texts{"1"}}); got != "01 - a.mp3|02 - b.mp3" {
		t.Error(got)
	}
	if got := names(FormatMP3, archiveFile{Name: "a.mp3", Format: "VBR MP3", Track: texts{"2/9"}}); got != "02 - a.mp3" {
		t.Error(got)
	}
}

// archive serves one concert with two untagged songs and a picture.
func (e *env) archive(damage *atomic.Int32) {
	e.t.Helper()
	dir := e.t.TempDir()
	e.song(filepath.Join(dir, "gd77d1t01.flac"))
	e.song(filepath.Join(dir, "gd77d1t02.flac"))
	if err := os.WriteFile(filepath.Join(dir, "back drop.jpg"), []byte("\xff\xd8\xff pic"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metadata/{id}", func(w http.ResponseWriter, r *http.Request) {
		var files []map[string]any
		for i, n := range []string{"gd77d1t01.flac", "gd77d1t02.flac", "back drop.jpg"} {
			b, _ := os.ReadFile(filepath.Join(dir, n))
			format := "Flac"
			if i == 2 {
				format = "JPEG"
			}
			files = append(files, map[string]any{"name": n, "source": "original", "format": format, "size": fmt.Sprint(len(b)),
				"md5": fmt.Sprintf("%x", md5.Sum(b)), "title": "Song " + fmt.Sprint(i+1)})
		}
		collection := "etree"
		if r.PathValue("id") == "other" {
			collection = "opensource_audio"
		}
		json.NewEncoder(w).Encode(map[string]any{"files": files, "metadata": map[string]any{"identifier": r.PathValue("id"),
			"title": "Grateful Dead Live at Barton Hall", "creator": "Grateful Dead", "date": "1977-05-08", "collection": []string{collection}}})
	})
	mux.HandleFunc("GET /download/{id}/{file}", func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(filepath.Join(dir, r.PathValue("file")))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if damage.Add(-1) >= 0 {
			b = append([]byte{}, b...)
			b[len(b)-1] ^= 1
		}
		w.Write(b)
	})
	srv := httptest.NewServer(mux)
	e.t.Cleanup(srv.Close)
	e.archiveBase, e.retryWait = srv.URL, time.Millisecond
}

func (e *env) waitFetches(ok func([]Fetch) bool) {
	e.t.Helper()
	for range 200 {
		if l := e.Status(context.Background()).Fetches; ok(l) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("fetches: %+v", e.Status(context.Background()).Fetches)
}

func TestFetchArchive(t *testing.T) {
	e := newEnv(t)
	var damage atomic.Int32
	damage.Store(1) // the first file arrives damaged once
	e.archive(&damage)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.runFetches(ctx) }()
	defer func() { cancel(); <-done }()

	if err := e.FetchArchive(ctx, Fetch{ID: "../x", Format: "flac"}); !errors.Is(err, ErrNotOffered) {
		t.Fatal(err)
	}
	// Something people uploaded themselves isn't offered, also when asked for.
	if err := e.FetchArchive(ctx, Fetch{ID: "other", Format: "flac"}); err != nil {
		t.Fatal(err)
	}
	e.waitFetches(func(l []Fetch) bool { return len(l) == 1 && l[0].State == "failed" && l[0].Error != "" })
	e.CancelFetch(ctx, "other")

	if err := e.FetchArchive(ctx, Fetch{ID: "gd77", Format: "flac"}); err != nil {
		t.Fatal(err)
	}
	e.waitFetches(func(l []Fetch) bool { return len(l) == 0 })
	if err := e.importPass(ctx); err != nil {
		t.Fatal(err)
	}
	album := filepath.Join(e.lib, "Music", "Grateful Dead", "Live at Barton Hall (1977)")
	for _, f := range []string{"01 - Song 1.flac", "02 - Song 2.flac", "cover.jpg"} {
		if _, err := os.Stat(filepath.Join(album, f)); err != nil {
			t.Error(err)
		}
	}
	if left, _ := os.ReadDir(e.in); len(left) != 0 {
		t.Errorf("left in the import folder: %v", left)
	}
}

// A download that was going on when Reelyard stopped starts again.
func TestFetchAfterRestart(t *testing.T) {
	e := newEnv(t)
	e.archive(new(atomic.Int32))
	ctx, cancel := context.WithCancel(context.Background())
	if err := e.o.Store.SetSetting(ctx, fetchesKey, []Fetch{{ID: "gd77", Format: "flac", State: "downloading"}}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); e.runFetches(ctx) }()
	defer func() { cancel(); <-done }()
	for range 200 {
		if entries, _ := os.ReadDir(e.in); slices.ContainsFunc(entries, func(d os.DirEntry) bool { return isUpload(d.Name()) }) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("not downloaded")
}

// Songs of a torrent are filed while the download stays for sharing.
func TestAddDownload(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), ".hack OST")
	e.song(filepath.Join(src, "a.flac"), "artist=A", "album=B", "title=One", "track=1")
	if err := os.WriteFile(filepath.Join(src, "setup.exe"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.AddDownload(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err := e.importPass(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := os.Stat(filepath.Join(e.lib, "Music", "A", "B", "01 - One.flac"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(filepath.Join(src, "a.flac"))
	if err != nil || !os.SameFile(a, b) {
		t.Error("the download should stay, sharing its disk space with the library:", err)
	}
	// A single file, and importing the same again.
	if err := e.AddDownload(ctx, filepath.Join(src, "a.flac")); err != nil {
		t.Fatal(err)
	}
	if err := e.importPass(ctx); err != nil {
		t.Fatal(err)
	}
	if p := e.Status(ctx).Problems; len(p) != 0 {
		t.Error(p)
	}
	if left, _ := os.ReadDir(e.in); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
	if err := e.AddDownload(ctx, filepath.Join(src, "setup.exe")); !errors.Is(err, ErrNoMusic) {
		t.Error(err)
	}
}
