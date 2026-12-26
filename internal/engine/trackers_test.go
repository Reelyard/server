package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reelyard/server/internal/store"
)

func TestParseTrackerList(t *testing.T) {
	got := parseTrackerList([]byte(strings.Join([]string{
		"udp://a.example:1337/announce", "", " UDP://A.example:1337/announce ", "udp://b.example:80",
		"http://c.example/announce", "wss://d.example/announce", "udp://noport.example/announce",
		"udp://127.0.0.1:1/announce", "udp://192.168.0.1:1/announce", "udp://router:1/announce", "udp://nas.local:1/announce",
		"udp://e.example:99999/announce", "udp://me@f.example:1/announce", "udp://93.184.216.34:6969/announce", "junk",
	}, "\r\n")))
	want := []string{"udp://a.example:1337/announce", "udp://b.example:80/announce", "udp://93.184.216.34:6969/announce"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
}

func listed(n int) []string {
	var l []string
	for i := range n {
		l = append(l, fmt.Sprintf("udp://t%d.example:6969/announce", i))
	}
	return l
}

func TestTrackersFor(t *testing.T) {
	e := &Engine{list: trackerList{Trackers: append(listed(80), DefaultTrackers...)}}
	own := []string{"http://own.example/announce", DefaultTrackers[0]}
	a := e.trackersFor("aa", own, false)
	if len(a) != maxTrackers || !slices.Equal(a[:2], own) {
		t.Fatalf("%d: %v", len(a), a)
	}
	for _, d := range DefaultTrackers {
		if n := len(slices.DeleteFunc(slices.Clone(a), func(u string) bool { return u != d })); n != 1 {
			t.Errorf("%s is there %d times", d, n)
		}
	}
	if !slices.Equal(a, e.trackersFor("aa", own, false)) {
		t.Error("the same torrent got other trackers")
	}
	if slices.Equal(a, e.trackersFor("bb", own, false)) {
		t.Error("every torrent gets the same trackers")
	}
	if p := e.trackersFor("aa", own, true); !slices.Equal(p, own) {
		t.Errorf("private: %v", p)
	}
	// Its own trackers are never cut, and then the list adds none.
	many := listed(30)
	if m := e.trackersFor("aa", many, false); len(m) != 30+len(DefaultTrackers) {
		t.Errorf("many: %d", len(m))
	}
	e.settings.TrackerListOff = true
	if off := e.trackersFor("aa", nil, false); !slices.Equal(off, DefaultTrackers) {
		t.Errorf("off: %v", off)
	}
}

func TestUpdateTrackerList(t *testing.T) {
	ctx := context.Background()
	var body atomic.Value
	var hits atomic.Int32
	body.Store(strings.Join(listed(10), "\n\n"))
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, body.Load())
	}))
	defer good.Close()
	bad := httptest.NewServer(http.NotFoundHandler())
	defer bad.Close()

	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	open := func() *Engine {
		e, err := New(ctx, Options{Store: st, Log: testLog(), DataDir: dir, DownloadDir: filepath.Join(dir, "dl"),
			NoDHT: true, NoDefaultTrackers: true, TrackerLists: []string{bad.URL, good.URL}, Now: func() time.Time { return time.Unix(0, now.Load()) }})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	// The first address fails, the second works.
	if d := e.updateTrackerList(ctx); d != listEvery || e.TrackerList().Count != 10 || e.TrackerList().Error != "" {
		t.Fatalf("%v %+v", d, e.TrackerList())
	}
	// Not due yet, also after a restart.
	e.Close()
	e = open()
	defer func() { e.Close() }()
	now.Add(int64(time.Hour))
	if d := e.updateTrackerList(ctx); d != listEvery-time.Hour || hits.Load() != 1 || e.TrackerList().Count != 10 {
		t.Fatalf("%v, %d hits, %+v", d, hits.Load(), e.TrackerList())
	}
	// A page that isn't the list doesn't replace it.
	now.Add(int64(listEvery))
	body.Store("<html>Please sign in to this Wi-Fi</html>")
	if d := e.updateTrackerList(ctx); d != listRetry || e.TrackerList().Count != 10 || e.TrackerList().Error == "" {
		t.Fatalf("%v %+v", d, e.TrackerList())
	}
	// Off: nothing is fetched. On again: right away, by the running loop.
	s := e.Settings()
	s.TrackerListOff = true
	if err := e.SetSettings(ctx, s); err != nil {
		t.Fatal(err)
	}
	n := hits.Load()
	if e.updateTrackerList(ctx); hits.Load() != n {
		t.Fatal("fetched while off")
	}
	body.Store(strings.Join(listed(12), "\n"))
	s.TrackerListOff = false
	if err := e.SetSettings(ctx, s); err != nil {
		t.Fatal(err)
	}
	for i := 0; e.TrackerList().Count != 12; i++ {
		if i > 100 {
			t.Fatalf("not fetched after turning it on: %+v", e.TrackerList())
		}
		time.Sleep(50 * time.Millisecond)
	}
}
