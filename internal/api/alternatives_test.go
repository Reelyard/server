package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reelyard/server/internal/auth"
	"github.com/reelyard/server/internal/config"
	"github.com/reelyard/server/internal/engine"
	"github.com/reelyard/server/internal/events"
	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/profile"
	"github.com/reelyard/server/internal/search"
	"github.com/reelyard/server/internal/store"
	"github.com/reelyard/server/internal/stremio"
	"github.com/reelyard/server/internal/suppliers"
)

func hash(c string) string { return strings.Repeat(c, 40) }

type altEnv struct {
	*client
	st       *store.Store
	lib      string
	searches *atomic.Int32
	ids      map[string]string // name → download id
}

func newAltServer(t *testing.T) altEnv {
	t.Helper()
	ctx := context.Background()
	searches := new(atomic.Int32)
	addon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			io.WriteString(w, `{"id":"x","version":"1.0.0","name":"Fake","types":["movie"],"resources":["stream"],"idPrefixes":["tt"]}`)
		case "/stream/movie/tt0063350.json":
			searches.Add(1)
			s := func(c, name string, seeders int) string {
				return fmt.Sprintf(`{"name":"Fake","title":"%s\n👤 %d 💾 2 GB","infoHash":"%s","fileIdx":0}`, name, seeders, hash(c))
			}
			io.WriteString(w, `{"streams":[`+strings.Join([]string{
				s("a", "Movie.1968.1080p.BluRay.x264-DEAD", 40),
				s("b", "Movie.1968.2160p.BluRay.x265-UHD", 300),
				s("c", "Movie.1968.1080p.WEB-DL.x264-GOOD", 50),
				s("d", "Movie.1968.1080p.WEB-DL.x264-NONE", 0),
				s("e", "Movie.1968.1080p.WEB-DL.x264-HAVE", 90),
				s("f", "Movie.1968.720p.CAM.x264-CAM", 900),
				s("1", "Movie.1968.1080p.WEB-DL.x264-FEW", 1),
				s("2", "Movie.1968.720p.WEB-DL.x264-LOW", 20),
			}, ",")+`]}`)
		case "/stream/movie/tt0063351.json":
			s := func(c, name string, seeders int) string {
				return fmt.Sprintf(`{"name":"Fake","title":"%s\n👤 %d 💾 2 GB","infoHash":"%s","fileIdx":0}`, name, seeders, hash(c))
			}
			io.WriteString(w, `{"streams":[`+strings.Join([]string{
				s("3", "Other.1970.1080p.WEB-DL.x264-ENG", 400),
				s("4", "Other.1970.720p.WEB-DL.PORTUGUESE.x264-SMALL", 90),
				s("5", "Other.1970.1080p.WEB-DL.PORTUGUESE.x264-RIGHT", 9),
				s("6", "Other.1970.1080p.WEB-DL.PORTUGUESE.x264-DEAD", 0),
			}, ",")+`]}`)
		case "/stream/movie/tt0063352.json":
			io.WriteString(w, `{"streams":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(addon.Close)

	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := profile.EnsureDefaults(ctx, st); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	add := func(name, h, titleID, state, msg string) {
		d, err := st.CreateDownload(ctx, store.NewDownload{InfoHash: h, FileIdx: 0, Name: name, TitleType: "movie", TitleID: titleID, TitleName: "Movie", Seeders: -1})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateDownload(ctx, d.ID, store.DownloadUpdate{State: &state, Error: &msg}); err != nil {
			t.Fatal(err)
		}
		ids[name] = fmt.Sprint(d.ID)
	}
	add("dead", hash("a"), "tt0063350", store.StatePaused, engine.NoPeersMsg)
	add("have", hash("e"), "tt0063350", store.StatePaused, "")
	add("stalled", hash("9"), "tt0063350", store.StateFailed, "Stalled: no progress for 30 minutes (no peers)")

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng, err := engine.New(ctx, engine.Options{Store: st, Bus: events.New(), Log: log, DataDir: dir, DownloadDir: filepath.Join(dir, "dl"),
		NoDHT: true, NoDefaultTrackers: true, Tick: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	sc := stremio.New("test")
	sup := &suppliers.Service{Store: st, Client: sc}
	if _, err := sup.Add(ctx, addon.URL+"/manifest.json"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(false)
	cfg.LibraryDir = filepath.Join(dir, "library")
	s := &Server{Importer: importer.New(importer.Options{Store: st, Suppliers: sup, Client: sc, LibraryDir: cfg.LibraryDir, Log: log}), Store: st, Auth: auth.New(st), Config: &cfg, Log: log, Engine: eng, Bus: events.New(), Suppliers: sup,
		Search: &search.Service{Suppliers: sup, Client: sc}}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := &client{t: t, srv: srv, c: &http.Client{Jar: jar}}
	if code, _ := c.do("POST", "/api/v1/setup", `{"username":"admin","password":"long enough pw"}`); code != 201 {
		t.Fatalf("setup: %d", code)
	}
	return altEnv{c, st, cfg.LibraryDir, searches, ids}
}

// groups lists the suggestions for a download by release group.
func (e altEnv) groups(name string) string {
	e.t.Helper()
	code, body := e.do("GET", "/api/v1/downloads/"+e.ids[name]+"/alternatives", "")
	if code != 200 {
		e.t.Fatalf("alternatives: %d %v", code, body)
	}
	var out []string
	for _, a := range body["alternatives"].([]any) {
		n := a.(map[string]any)["stream"].(map[string]any)["torrentName"].(string)
		out = append(out, n[strings.LastIndex(n, "-")+1:])
	}
	return strings.Join(out, " ")
}

func TestAlternativesForStarvedDownload(t *testing.T) {
	e := newAltServer(t)

	// Same resolution first, then by seeders; not itself, unseeded, camera
	// copies or releases already in the list.
	if got := e.groups("dead"); got != "GOOD UHD LOW" {
		t.Fatalf("suggestions: %q", got)
	}
	if got := e.groups("stalled"); got == "" {
		t.Fatal("a stalled download should get suggestions too")
	}
	if got := e.groups("have"); got != "" {
		t.Fatalf("paused by hand, but got %q", got)
	}
	if n := e.searches.Load(); n != 1 {
		t.Fatalf("suppliers asked %d times; want once, then the cache", n)
	}

	replace := "/api/v1/downloads/" + e.ids["dead"] + "/replace"
	if code, _ := e.do("POST", replace, `{"key":"`+hash("d")+`:0"}`); code != 409 {
		t.Fatalf("replace with something not suggested: %d", code)
	}
	code, body := e.do("POST", replace, `{"key":"`+hash("c")+`:0"}`)
	if code != 201 {
		t.Fatalf("replace: %d %v", code, body)
	}
	if d := body["download"].(map[string]any); d["infoHash"] != hash("c") || d["titleId"] != "tt0063350" || d["seeders"].(float64) != 50 {
		t.Fatalf("replacement: %v", d)
	}
	if code, _ := e.do("GET", "/api/v1/downloads/"+e.ids["dead"]+"/alternatives", ""); code != 404 {
		t.Fatalf("the stopped download should be gone: %d", code)
	}
	// The dead release isn't offered to others, nor is the one now in use.
	if got := e.groups("stalled"); got != "UHD LOW FEW" {
		t.Fatalf("after replacing: %q", got)
	}
}

// A tracked title's suggestions follow its profile; a download the tracker
// is handling gets none.
func TestAlternativesForTrackedTitle(t *testing.T) {
	ctx := context.Background()
	e := newAltServer(t)
	ti, err := e.st.CreateTitle(ctx, &store.Title{IMDbID: "tt0063350", Type: "movie", Name: "Movie", ProfileID: 1, Monitor: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.UpsertItem(ctx, store.Item{TitleID: ti.ID, ItemID: "tt0063350", Name: "Movie", Monitored: true, State: store.ItemMissing}); err != nil {
		t.Fatal(err)
	}
	if got := e.groups("dead"); got != "GOOD LOW" { // HD 1080p: no 4K, at least 3 seeders
		t.Fatalf("suggestions: %q", got)
	}
	it, err := e.st.ItemByItemID(ctx, "tt0063350")
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	fmt.Sscan(e.ids["dead"], &id)
	state := store.ItemDownloading
	if err := e.st.UpdateItem(ctx, it.ID, store.ItemUpdate{State: &state, DownloadID: &id}); err != nil {
		t.Fatal(err)
	}
	if got := e.groups("dead"); got != "" {
		t.Fatalf("the tracker replaces this one itself, but got %q", got)
	}
}
