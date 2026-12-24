package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/reelyard/server/internal/store"
)

func torrentFile(t *testing.T, private bool) []byte {
	t.Helper()
	info := metainfo.Info{Name: "Artist - Album", PieceLength: 32 << 10, Pieces: make([]byte, 20), Private: &private,
		Files: []metainfo.FileInfo{{Path: []string{"01.flac"}, Length: 10}, {Path: []string{"Art", "cover.jpg"}, Length: 5}}}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bencode.Marshal(metainfo.MetaInfo{InfoBytes: ib, Announce: "http://tracker.example/abc/announce"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParse(t *testing.T) {
	r, err := ParseMagnet(" magnet:?xt=urn:btih:51340689c960f0778a4387aef9b4b52fd08390cd&dn=Some+Album&tr=udp%3A%2F%2Ft.example%3A1 ")
	if err != nil || r.InfoHash != "51340689c960f0778a4387aef9b4b52fd08390cd" || r.Name != "Some Album" || len(r.Sources) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{"", "https://example.com/x", "magnet:?dn=nothing", "magnet:?xt=urn:btih:zz"} {
		if _, err := ParseMagnet(bad); err != ErrBadTorrent {
			t.Errorf("%q: %v", bad, err)
		}
	}
	r, files, err := ParseTorrent(torrentFile(t, false))
	if err != nil || r.Name != "Artist - Album" || len(files) != 2 || files[1] != "Art/cover.jpg" || len(r.Sources) != 1 || len(r.InfoHash) != 40 {
		t.Fatalf("%+v %v %v", r, files, err)
	}
	for _, bad := range []string{"", "nonsense", "de", "d4:infodee"} {
		if _, _, err := ParseTorrent([]byte(bad)); err != ErrBadTorrent {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// A .torrent file's own metadata is used, and a private torrent is only
// announced to its own trackers.
func TestPrivateTorrentTrackers(t *testing.T) {
	for _, private := range []bool{true, false} {
		dir := t.TempDir()
		st, err := store.Open(context.Background(), filepath.Join(dir, "e.db"))
		if err != nil {
			t.Fatal(err)
		}
		e := newEngine(t, st, dir, filepath.Join(dir, "dl"))
		e.mu.Lock()
		e.opts.NoDefaultTrackers = false
		e.mu.Unlock()
		old := DefaultTrackers
		DefaultTrackers = []string{"http://127.0.0.1:1/announce"}
		r, _, _ := ParseTorrent(torrentFile(t, private))
		r.Sources = []string{"http://127.0.0.1:2/announce"}
		d, err := e.Add(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; ; i++ {
			s, _ := e.Get(d.ID)
			if s.State == store.StateDownloading && s.Size == 15 {
				break
			}
			if i > 100 {
				t.Fatalf("no metadata: %+v", s)
			}
			time.Sleep(50 * time.Millisecond)
		}
		e.mu.Lock()
		mi := e.jobs[d.ID].t.Metainfo()
		n := len(mi.UpvertedAnnounceList())
		e.mu.Unlock()
		if want := map[bool]int{true: 1, false: 2}[private]; n != want {
			t.Errorf("private %v: %d trackers, want %d", private, n, want)
		}
		e.Close()
		st.Close()
		DefaultTrackers = old
	}
}
