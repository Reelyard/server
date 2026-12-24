package importer

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/reelyard/server/internal/engine"
	"github.com/reelyard/server/internal/store"
)

func TestImportMusicDownload(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dl := &fakeDownloads{states: map[int64]string{}, msgs: map[int64]string{}, d: map[int64]*engine.Status{
		1: {Download: store.Download{ID: 1, State: store.StateSeeding, TitleType: store.TitleMusic, FilePath: "hash/Album", Size: 1, DoneBytes: 1}},
	}}
	var got string
	var fail error
	im := New(Options{Store: st, Downloads: dl, Log: slog.New(slog.DiscardHandler), DownloadDir: dir,
		Music: func(_ context.Context, src string) error { got = src; return fail }})
	if err := im.Import(context.Background(), 1); err != nil || dl.states[1] != store.ImportImported || got != filepath.Join(dir, "hash", "Album") {
		t.Fatalf("%v %s %s", err, dl.states[1], got)
	}
	fail = errors.New("there is no music in this download")
	if err := im.Import(context.Background(), 1); err == nil || dl.states[1] != store.ImportFailed || dl.msgs[1] != fail.Error() {
		t.Fatalf("%v %s %s", err, dl.states[1], dl.msgs[1])
	}
}
