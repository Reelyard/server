package tracker

import (
	"context"
	"strings"
	"testing"

	"github.com/reelyard/server/internal/engine"
	"github.com/reelyard/server/internal/store"
)

func TestFollowReplacements(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		change  func(*store.Download)
		remove  bool
		why     string // "" when it goes on
		blocked bool
	}{
		"downloading": {change: func(d *store.Download) {}},
		"no good": {change: func(d *store.Download) {
			d.State, d.ImportState, d.ImportError = store.StateSeeding, store.ImportRejected, "It has no Portuguese audio after all"
		}, why: "It has no Portuguese audio after all", blocked: true},
		"failed":   {change: func(d *store.Download) { d.State, d.Error = store.StateFailed, "Stalled" }, why: "the download failed: Stalled", blocked: true},
		"no peers": {change: func(d *store.Download) { d.State, d.Error = store.StatePaused, engine.NoPeersMsg }, why: "nobody was sharing the release", blocked: true},
		"removed":  {remove: true, why: "the download was removed"},
	} {
		t.Run(name, func(t *testing.T) {
			tr, st, fd, _ := setup(t)
			mf, err := st.UpsertMediaFile(ctx, &store.MediaFile{TitleType: "movie", TitleID: "tt0063350", TitleName: "Night", Path: "Movies/a.mkv", Method: "copy"})
			if err != nil {
				t.Fatal(err)
			}
			hash := strings.Repeat("a", 40)
			d, err := fd.Add(ctx, engine.AddRequest{InfoHash: hash, Name: "New"})
			if err != nil {
				t.Fatal(err)
			}
			rep := store.Replacement{MediaFileID: mf.ID, DownloadID: &d.ID, Lang: "pt", InfoHash: hash, FileIdx: -1, Name: "New"}
			if err := st.StartReplacement(ctx, rep); err != nil {
				t.Fatal(err)
			}
			if err := st.StartReplacement(ctx, rep); err != store.ErrDuplicate {
				t.Fatalf("a second one: %v", err)
			}
			if c.remove {
				fd.Remove(ctx, d.ID, true)
			} else {
				fd.set(d.ID, func(s *engine.Status) { c.change(&s.Download) })
			}
			tr.Pass(ctx)
			r, err := st.Replacement(ctx, mf.ID)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]string{true: store.ReplaceDownloading, false: store.ReplaceFailed}[c.why == ""]; r.State != want || r.Error != c.why {
				t.Errorf("state %q %q, want %q %q", r.State, r.Error, want, c.why)
			}
			if b, _ := st.BlockedFor(ctx, "tt0063350"); b[hash] != c.blocked {
				t.Errorf("blocked: %v", b)
			}
			if _, err := fd.Get(d.ID); (err == nil) != (c.why == "") {
				t.Errorf("the download: %v", err)
			}
			if _, err := st.GetMediaFile(ctx, mf.ID); err != nil {
				t.Errorf("the library file: %v", err)
			}
		})
	}
}
