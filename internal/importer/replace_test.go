package importer

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reelyard/server/internal/engine"
	"github.com/reelyard/server/internal/metadata"
	"github.com/reelyard/server/internal/store"
	"github.com/reelyard/server/internal/stremio"
	"github.com/reelyard/server/internal/suppliers"
)

func TestReplace(t *testing.T) {
	oldRetry := replaceRetry
	replaceRetry = time.Hour
	t.Cleanup(func() { replaceRetry = oldRetry })
	ctx := context.Background()
	srv := addons(t)
	const dir = "Movies/Night of the Living Dead (1968)/Night of the Living Dead (1968)"

	type env struct {
		im      *Importer
		st      *store.Store
		fd      *fakeDownloads
		lib     string
		mf      *store.MediaFile
		d       int64
		readers *Readers
	}
	// An English file in the library at rel, and a finished download to replace it.
	setup := func(t *testing.T, rel string, langs ...string) env {
		base := t.TempDir()
		e := env{lib: filepath.Join(base, "library"), readers: &Readers{}}
		dl := filepath.Join(base, "downloads")
		full := filepath.Join(e.lib, rel)
		os.MkdirAll(filepath.Dir(full), 0o755)
		makeVideo(t, full, "eng")
		os.MkdirAll(filepath.Join(dl, "aaa"), 0o755)
		src := filepath.Join(dl, "aaa", "new.mkv")
		makeVideo(t, src, langs...)
		st, err := store.Open(ctx, filepath.Join(base, "h.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		e.st = st
		SaveSettings(ctx, st, Settings{SubtitleLangs: []string{}})
		client := stremio.New("test")
		sup := &suppliers.Service{Store: st, Client: client}
		if _, err := sup.Add(ctx, srv.URL+"/subs/manifest.json"); err != nil {
			t.Fatal(err)
		}
		meta := metadata.New(client)
		meta.Base = srv.URL + "/cinemeta"
		if e.mf, err = st.UpsertMediaFile(ctx, &store.MediaFile{TitleType: "movie", TitleID: "tt0063350", TitleName: "Night", Path: rel, Size: 1, Method: MethodCopy, DurationSec: 2}); err != nil {
			t.Fatal(err)
		}
		for l, source := range map[string]string{"en": "Test Subs", "fr": SourceUpload} {
			if err := SaveSubtitle(ctx, st, e.lib, e.mf, l, []byte("old "+l), source, "0"); err != nil {
				t.Fatal(err)
			}
		}
		d, err := st.CreateDownload(ctx, store.NewDownload{InfoHash: strings.Repeat("a", 40), Name: "New.Release"})
		if err != nil {
			t.Fatal(err)
		}
		e.d = d.ID
		fi, _ := os.Stat(src)
		e.fd = &fakeDownloads{d: map[int64]*engine.Status{d.ID: {Download: store.Download{ID: d.ID, State: store.StateSeeding, Name: d.Name,
			FilePath: "aaa/new.mkv", Size: fi.Size(), DoneBytes: fi.Size(), TitleType: "movie", TitleID: "tt0063350", TitleName: "Night"}}},
			states: map[int64]string{}, msgs: map[int64]string{}}
		if err := st.StartReplacement(ctx, store.Replacement{MediaFileID: e.mf.ID, DownloadID: &d.ID, Lang: "pt", InfoHash: d.InfoHash, Name: d.Name}); err != nil {
			t.Fatal(err)
		}
		e.im = New(Options{Store: st, Downloads: e.fd, Meta: meta, Suppliers: sup, Client: client, Readers: e.readers,
			Log: slog.New(slog.NewTextHandler(io.Discard, nil)), LibraryDir: e.lib, DownloadDir: dl})
		return e
	}
	files := func(e env) string {
		entries, _ := os.ReadDir(filepath.Join(e.lib, "Movies/Night of the Living Dead (1968)"))
		var out []string
		for _, x := range entries {
			out = append(out, strings.TrimPrefix(x.Name(), "Night of the Living Dead (1968)"))
		}
		return strings.Join(out, "|")
	}
	firstLang := func(e env, rel string) string {
		info, err := ReadAudio(ctx, filepath.Join(e.lib, rel))
		if err != nil || len(info.Tracks) == 0 {
			t.Fatalf("read %s: %+v %v", rel, info, err)
		}
		return info.Tracks[0].Lang
	}
	// The untouched state: the old file, playing English.
	intact := func(t *testing.T, e env) {
		t.Helper()
		now, err := e.st.GetMediaFile(ctx, e.mf.ID)
		if err != nil || now.Path != e.mf.Path || !now.ImportedAt.Equal(e.mf.ImportedAt) || firstLang(e, e.mf.Path) != "en" {
			t.Fatalf("the old file changed: %+v %v", now, err)
		}
		if strings.Contains(files(e), ".reelyard-") {
			t.Fatalf("leftovers: %s", files(e))
		}
	}
	// What the test videos are named after.
	probe := filepath.Join(t.TempDir(), "x.mkv")
	makeVideo(t, probe, "eng")
	pr, ok, err := ProbeFile(ctx, probe)
	if !ok || err != nil {
		t.Skip("ffprobe not installed")
	}
	same := dir + " - " + pr.Resolution + ".mkv"

	for name, rel := range map[string]string{"another name": dir + " - 720p.mkv", "the same name": same} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, rel, "eng", "por")
			if err := e.im.Import(ctx, e.d); err != nil || e.fd.states[e.d] != store.ImportImported {
				t.Fatalf("replace: %v %q %q", err, e.fd.states[e.d], e.fd.msgs[e.d])
			}
			now, err := e.st.GetMediaFile(ctx, e.mf.ID)
			if err != nil || now.Path != same || now.DownloadID == nil || *now.DownloadID != e.d || now.Method != MethodRemux || firstLang(e, same) != "pt" {
				t.Fatalf("row: %+v %v", now, err)
			}
			if got, want := files(e), " - "+pr.Resolution+".en.srt| - "+pr.Resolution+".fr.srt| - "+pr.Resolution+".mkv"; got != want {
				t.Errorf("files: %s, want %s", got, want)
			}
			// The supplier's subtitle was fetched again; the user's own stays.
			stem := filepath.Join(e.lib, strings.TrimSuffix(same, "mkv"))
			if b, _ := os.ReadFile(stem + "en.srt"); !strings.Contains(string(b), "Hello") {
				t.Errorf("en: %q", b)
			}
			if b, _ := os.ReadFile(stem + "fr.srt"); string(b) != "old fr" {
				t.Errorf("fr: %q", b)
			}
			if len(now.Subtitles) != 2 {
				t.Errorf("subtitles: %+v", now.Subtitles)
			}
			if _, err := e.st.Replacement(ctx, e.mf.ID); err != store.ErrNotFound {
				t.Errorf("the replacement is still there: %v", err)
			}
			// Again, as after a restart: nothing more happens.
			if err := e.im.Import(ctx, e.d); err != nil && e.fd.states[e.d] != store.ImportFailed {
				t.Errorf("again: %v", err)
			}
			if firstLang(e, same) != "pt" {
				t.Error("importing again changed the file")
			}
		})
	}

	t.Run("without the language", func(t *testing.T) {
		e := setup(t, same, "eng", "fre")
		if err := e.im.Import(ctx, e.d); err != nil || e.fd.states[e.d] != store.ImportRejected || !strings.Contains(e.fd.msgs[e.d], "no Portuguese audio") {
			t.Fatalf("%v %q %q", err, e.fd.states[e.d], e.fd.msgs[e.d])
		}
		intact(t, e)
	})
	t.Run("too short", func(t *testing.T) {
		e := setup(t, same, "por")
		e.mf.DurationSec = 6000
		if _, err := e.st.UpsertMediaFile(ctx, e.mf); err != nil {
			t.Fatal(err)
		}
		e.mf, _ = e.st.GetMediaFile(ctx, e.mf.ID)
		if err := e.im.Import(ctx, e.d); err != nil || e.fd.states[e.d] != store.ImportRejected || !strings.Contains(e.fd.msgs[e.d], "minutes long") {
			t.Fatalf("%v %q %q", err, e.fd.states[e.d], e.fd.msgs[e.d])
		}
		intact(t, e)
	})
	t.Run("name taken", func(t *testing.T) {
		e := setup(t, dir+" - 720p.mkv", "por")
		os.WriteFile(filepath.Join(e.lib, same), []byte("mine"), 0o644)
		if err := e.im.Import(ctx, e.d); err == nil || e.fd.states[e.d] != store.ImportFailed {
			t.Fatalf("%v %q", err, e.fd.states[e.d])
		}
		if b, _ := os.ReadFile(filepath.Join(e.lib, same)); string(b) != "mine" {
			t.Fatal("someone's file was overwritten")
		}
		if r, err := e.st.Replacement(ctx, e.mf.ID); err != nil || r.State != store.ReplaceFailed {
			t.Fatalf("replacement: %+v %v", r, err)
		}
		intact(t, e)
	})
	t.Run("watched", func(t *testing.T) {
		e := setup(t, same, "por")
		stop := e.readers.Start(same)
		if err := e.im.Import(ctx, e.d); err != errLater {
			t.Fatalf("while watched: %v", err)
		}
		if r, err := e.st.Replacement(ctx, e.mf.ID); err != nil || r.State != store.ReplaceWaiting {
			t.Fatalf("replacement: %+v %v", r, err)
		}
		intact(t, e)
		stop()
		e.im.o.Readers = &Readers{}
		if err := e.im.Import(ctx, e.d); err != nil || firstLang(e, same) != "pt" {
			t.Fatalf("afterwards: %v", err)
		}
	})
}
