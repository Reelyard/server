package music

import (
	"archive/zip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/time/rate"

	"github.com/reelyard/server/internal/store"
)

func TestNamesFromDir(t *testing.T) {
	for dir, want := range map[string]Names{
		"Daft Punk - Discovery (2001) [FLAC 24-96]":  {"Daft Punk", "Discovery", 2001},
		"Daft Punk/Discovery":                        {"Daft Punk", "Discovery", 0},
		"upload-abcdefgh/Daft Punk/Discovery (2001)": {"Daft Punk", "Discovery", 2001},
		"upload-abcdefgh":                            {},
		"":                                           {},
		"Discovery":                                  {"", "Discovery", 0},
	} {
		if got := namesFromDir(dir); got != want {
			t.Errorf("%q: got %+v, want %+v", dir, got, want)
		}
	}
}

func TestPaths(t *testing.T) {
	if got := AlbumPath("AC/DC", "Who Made Who?", 1986); got != "Music/AC DC/Who Made Who (1986)" {
		t.Error(got)
	}
	// A leading dot would hide the folder.
	if got := AlbumPath("...And You Will Know Us", "..", 0); got != "Music/And You Will Know Us/Unknown" {
		t.Error(got)
	}
	if got := TrackName(2, 3, true, "One", ".FLAC"); got != "2-03 - One.flac" {
		t.Error(got)
	}
	for rel, want := range map[string]string{"a.mp3": "", "A/B/CD 1/a.mp3": "A/B", "A/B/Disc2/a.mp3": "A/B", "A/Discovery/a.mp3": "A/Discovery", "CD1/a.mp3": "CD1"} {
		if got := albumDir(rel); got != want {
			t.Errorf("%s: %q, want %q", rel, got, want)
		}
	}
}

func tagged(rel, artist, albumArtist, album string, track int) song {
	return song{file: file{rel: rel}, tags: &Tags{Title: rel, Artist: artist, AlbumArtist: albumArtist, Album: album, Track: track}}
}

func TestPlanAlbumArtist(t *testing.T) {
	one := func(songs ...song) string {
		t.Helper()
		a, un := plan(songs, Names{}, Names{})
		if len(a) != 1 || len(un) != 0 {
			t.Fatalf("%d albums, %d unnamed", len(a), len(un))
		}
		return a[0].artist
	}
	if got := one(tagged("1", "Santana", "", "S", 1), tagged("2", "Santana feat. Rob Thomas", "", "S", 2), tagged("3", "Santana", "", "S", 3)); got != "Santana" {
		t.Error("featured artists:", got)
	}
	if got := one(tagged("1", "A", "", "Hits", 1), tagged("2", "B", "", "Hits", 2), tagged("3", "C", "", "Hits", 3)); got != variousArtists {
		t.Error("compilation:", got)
	}
	// Two artists' "Greatest Hits" dropped together stay apart.
	a, _ := plan([]song{tagged("1", "Queen", "", "Greatest Hits", 1), tagged("2", "ABBA", "", "Greatest Hits", 1)}, Names{}, Names{})
	if len(a) != 2 {
		t.Errorf("got %d albums", len(a))
	}
}

func TestSameName(t *testing.T) {
	if !sameName("Simon & Garfunkel", "simon and garfunkel") || sameName("Beat", "Beatles") || sameName("÷", "×") {
		t.Error("sameName")
	}
	if got := edition.ReplaceAllString("Rumours (Super Deluxe Edition)", ""); got != "Rumours" {
		t.Error(got)
	}
	if got := edition.ReplaceAllString("(What's the Story) Morning Glory?", ""); got != "(What's the Story) Morning Glory?" {
		t.Error(got)
	}
}

type env struct {
	*Service
	t        *testing.T
	in, lib  string
	imported int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " isn't installed")
		}
	}
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{t: t, in: filepath.Join(dir, "in"), lib: filepath.Join(dir, "lib")}
	for _, d := range []string{e.in, e.lib} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.Service = New(Options{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), LibraryDir: e.lib, ImportDir: e.in,
		UserAgent: "test", OnImported: func() { e.imported++ }})
	// Nothing in a test may reach the real services.
	e.mbBase, e.caaBase = "http://127.0.0.1:1", "http://127.0.0.1:1"
	e.limit = rate.NewLimiter(rate.Inf, 1)
	return e
}

// song writes a short tone with tags ("artist=X").
func (e *env) song(p string, tags ...string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "sine=duration=1", "-map_metadata", "-1"}
	for _, tag := range tags {
		args = append(args, "-metadata", tag)
	}
	if out, err := exec.Command("ffmpeg", append(args, p)...).CombinedOutput(); err != nil {
		e.t.Fatalf("ffmpeg: %v %s", err, out)
	}
}

func (e *env) write(p, content string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) pass(times int) {
	e.t.Helper()
	for range times {
		if err := e.importPass(context.Background()); err != nil {
			e.t.Fatal(err)
		}
	}
}

func files(t *testing.T, root string) []string {
	t.Helper()
	out := []string{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && p != root && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

func (e *env) wantFiles(root string, want ...string) {
	e.t.Helper()
	got := files(e.t, root)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		e.t.Fatalf("files are\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func (e *env) albums() []store.MusicAlbum {
	e.t.Helper()
	a, err := e.o.Store.ListMusicAlbums(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func TestImportAlbum(t *testing.T) {
	e := newEnv(t)
	d := filepath.Join(e.in, "whatever")
	common := []string{"album_artist=Daft Punk", "album=Discovery", "date=2001-03-12"}
	e.song(filepath.Join(d, "CD1", "a.flac"), append(common, "artist=Daft Punk", "title=One More Time", "track=1/2", "disc=1/2")...)
	e.song(filepath.Join(d, "CD2", "b.mp3"), append(common, "artist=Daft Punk", "title=Face to Face", "track=1/1", "disc=2/2")...)
	e.write(filepath.Join(d, "Artwork", "scan.jpg"), "picture")
	e.write(filepath.Join(d, "booklet.pdf"), "pdf")
	e.write(filepath.Join(d, "CD1", "a.lrc"), "[00:01]words")
	e.write(filepath.Join(d, "Thumbs.db"), "junk")

	e.pass(1)
	e.wantFiles(e.lib) // still being copied, for all Reelyard knows
	if s := e.Status(context.Background()); s.Waiting != 1 {
		t.Fatalf("waiting %d", s.Waiting)
	}
	e.pass(1)
	const a = "Music/Daft Punk/Discovery (2001)/"
	e.wantFiles(e.lib, a+"1-01 - One More Time.flac", a+"1-01 - One More Time.lrc", a+"2-01 - Face to Face.mp3", a+"cover.jpg", a+"booklet.pdf")
	e.wantFiles(e.in)
	if left, _ := os.ReadDir(e.in); len(left) != 0 {
		t.Errorf("empty folders left behind: %v", left)
	}
	al := e.albums()
	if len(al) != 1 || al[0].Artist != "Daft Punk" || al[0].Year != 2001 || al[0].Tracks != 2 || al[0].Cover != a+"cover.jpg" || e.imported != 1 {
		t.Fatalf("%+v imported=%d", al, e.imported)
	}
	tr, _ := e.o.Store.ListMusicTracks(context.Background(), al[0].ID)
	if tr[0].Title != "One More Time" || tr[0].Codec != "flac" || tr[0].BitDepth != 16 || tr[0].SampleRate != 44100 || tr[0].DurationSec != 1 || tr[1].Codec != "mp3" || tr[1].Disc != 2 {
		t.Fatalf("%+v", tr)
	}
}

func TestImportUnfinished(t *testing.T) {
	e := newEnv(t)
	p := filepath.Join(e.in, "x", "1.mp3")
	e.song(p, "artist=A", "album=B", "title=T", "track=1")
	e.write(filepath.Join(e.in, "x", "2.mp3.part"), "half")
	e.pass(3)
	e.wantFiles(e.lib)
	os.Remove(filepath.Join(e.in, "x", "2.mp3.part"))
	e.pass(2)
	e.wantFiles(e.lib, "Music/A/B/01 - T.mp3")
}

func TestImportDuplicates(t *testing.T) {
	e := newEnv(t)
	tags := []string{"artist=A", "album=B", "title=T", "track=1"}
	first := filepath.Join(e.in, "x", "1.flac")
	e.song(first, tags...)
	b, _ := os.ReadFile(first)
	e.pass(2)
	e.wantFiles(e.lib, "Music/A/B/01 - T.flac")

	// The same file again is dropped.
	e.write(first, string(b))
	e.pass(2)
	e.wantFiles(e.in)
	// Another version is kept and reported, and the library isn't touched.
	e.song(filepath.Join(e.in, "x", "1.mp3"), tags...)
	e.pass(2)
	e.wantFiles(e.in, "x/1.mp3")
	e.wantFiles(e.lib, "Music/A/B/01 - T.flac")
	p := e.Status(context.Background()).Problems
	if len(p) != 1 || p[0].NeedsNames || !strings.Contains(p[0].Reason, "different version") {
		t.Fatalf("%+v", p)
	}
	// Reported once, not on every pass, and gone when the file is.
	e.pass(3)
	log, _ := e.o.Store.ListActivity(context.Background(), 0)
	warns := 0
	for _, a := range log {
		if a.Level == "warn" {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("%d warnings", warns)
	}
	os.Remove(filepath.Join(e.in, "x", "1.mp3"))
	e.pass(1)
	if p := e.Status(context.Background()).Problems; len(p) != 0 {
		t.Errorf("%+v", p)
	}
}

func TestImportWithoutTags(t *testing.T) {
	e := newEnv(t)
	e.song(filepath.Join(e.in, "Some Artist - Some Album (1999)", "03 - Third.wav"))
	e.song(filepath.Join(e.in, "mystery", "01 Song.wav"))
	e.write(filepath.Join(e.in, "broken", "x.mp3"), "not music")
	e.pass(2)
	e.wantFiles(e.lib, "Music/Some Artist/Some Album (1999)/03 - Third.wav")
	p := e.Status(context.Background()).Problems
	if len(p) != 2 || p[0].Folder != "broken" || p[0].NeedsNames || p[1].Folder != "mystery" || !p[1].NeedsNames {
		t.Fatalf("%+v", p)
	}
	if err := e.ImportAs("../..", Names{"A", "B", 0}); err != ErrNoFolder {
		t.Errorf("outside the import folder: %v", err)
	}
	if err := e.ImportAs("mystery", Names{"Me", "Mine", 2020}); err != nil {
		t.Fatal(err)
	}
	e.pass(1)
	e.wantFiles(filepath.Join(e.lib, "Music", "Me"), "Mine (2020)/01 - Song.wav")
	// WAV files keep no names, so a new scan has to get them from the folders.
	if err := e.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a := e.albums(); len(a) != 2 || a[0].Artist != "Me" || a[0].Title != "Mine" || a[0].Year != 2020 {
		t.Fatalf("%+v", a)
	}
}

// What only the import folder or the user said must survive in the library.
func TestImportKeepsNames(t *testing.T) {
	e := newEnv(t)
	e.song(filepath.Join(e.in, "x", "CD1", "1.mp3"), "artist=A", "album=B", "title=One", "track=1")
	e.song(filepath.Join(e.in, "x", "CD2", "1.mp3"), "artist=A", "album=B", "title=Two", "track=1")
	e.song(filepath.Join(e.in, "1.mp3"), "artist=Orchestra", "title=Theme", "track=1")
	e.pass(2)
	if err := e.ImportAs("", Names{"Composer", "Film Music", 1977}); err != nil {
		t.Fatal(err)
	}
	e.pass(1)
	a := e.albums()
	if len(a) != 2 || a[1].Artist != "Composer" || a[1].Title != "Film Music" || a[1].Year != 1977 {
		t.Fatalf("%+v", a)
	}
	tr, _ := e.o.Store.ListMusicTracks(context.Background(), a[0].ID)
	if len(tr) != 2 || tr[0].Disc != 1 || tr[1].Disc != 2 || tr[1].Title != "Two" {
		t.Fatalf("%+v", tr)
	}
}

func TestUploadZip(t *testing.T) {
	e := newEnv(t)
	src := filepath.Join(t.TempDir(), "s.flac")
	e.song(src, "artist=A", "album=B", "title=T", "track=1", "date=2010")
	b, _ := os.ReadFile(src)
	pack := func(names ...string) string {
		var sb strings.Builder
		z := zip.NewWriter(&sb)
		for _, n := range names {
			w, _ := z.Create(n)
			if isAudio(n) {
				w.Write(b)
			} else {
				io.WriteString(w, "x")
			}
		}
		z.Close()
		return sb.String()
	}
	const batch = "abcdefgh12"
	if err := e.SaveUpload(batch, "A - B.zip", strings.NewReader(pack("A - B/01.flac", "A - B/cover.jpg", "__MACOSX/A - B/._01.flac")), -1); err != nil {
		t.Fatal(err)
	}
	e.pass(3)
	e.wantFiles(e.lib) // not finished yet
	if err := e.FinishUpload(batch); err != nil {
		t.Fatal(err)
	}
	e.pass(1)
	e.wantFiles(e.lib, "Music/A/B (2010)/01 - T.flac", "Music/A/B (2010)/cover.jpg")
	if left, _ := os.ReadDir(e.in); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}

	// Nothing escapes the import folder, and a bad .zip stays where it is.
	e.write(filepath.Join(e.in, "evil.zip"), pack("../../evil.flac"))
	e.write(filepath.Join(e.in, "docs.zip"), pack("readme.txt"))
	e.pass(2)
	e.wantFiles(e.in, "docs.zip", "evil.zip")
	if p := e.Status(context.Background()).Problems; len(p) != 2 {
		t.Errorf("%+v", p)
	}
	for _, bad := range []string{"../x.mp3", "/etc/x.mp3", "run.sh", ""} {
		if err := e.SaveUpload(batch, bad, strings.NewReader("x"), 1); err != ErrBadUpload {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := e.SaveUpload("../abcdefgh", "x.mp3", strings.NewReader("x"), 1); err != ErrBadUpload {
		t.Errorf("batch: %v", err)
	}
}

func TestScan(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	scan := func() {
		t.Helper()
		if err := e.Scan(ctx); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(e.lib, "Music", "X", "Y", "1.mp3")
	e.song(p, "artist=X", "album=Y", "title=Old", "track=1")
	e.song(filepath.Join(e.lib, "Music", "X", "Y", "2.mp3"), "artist=X", "album=Y", "title=Two", "track=2")
	scan()
	a := e.albums()
	if len(a) != 1 || a[0].Tracks != 2 || a[0].Cover != "" {
		t.Fatalf("%+v", a)
	}
	id := a[0].ID

	// Re-tagged, a cover added, a file removed: the album stays the same one.
	e.song(p, "artist=X", "album=Y", "title=New title", "track=1")
	e.write(filepath.Join(e.lib, "Music", "X", "Y", "Folder.jpg"), "pic")
	os.Remove(filepath.Join(e.lib, "Music", "X", "Y", "2.mp3"))
	scan()
	a = e.albums()
	if len(a) != 1 || a[0].ID != id || a[0].Tracks != 1 || a[0].Cover != "Music/X/Y/Folder.jpg" {
		t.Fatalf("%+v", a)
	}
	tr, _ := e.o.Store.ListMusicTracks(ctx, id)
	if tr[0].Title != "New title" {
		t.Fatalf("%+v", tr)
	}
	// Removing only the cover is noticed too.
	os.Remove(filepath.Join(e.lib, "Music", "X", "Y", "Folder.jpg"))
	scan()
	if a = e.albums(); a[0].Cover != "" {
		t.Fatalf("%+v", a)
	}

	// An empty library folder is an unplugged disk; a missing Music folder
	// next to other things is a deleted one.
	if err := os.Rename(filepath.Join(e.lib, "Music"), filepath.Join(e.in, "away")); err != nil {
		t.Fatal(err)
	}
	scan()
	if len(e.albums()) != 1 {
		t.Fatal("forgot the library of a missing disk")
	}
	e.write(filepath.Join(e.lib, "Movies", "x.mkv"), "x")
	scan()
	if len(e.albums()) != 0 {
		t.Fatal("kept a deleted library")
	}
}

func TestEmbeddedCover(t *testing.T) {
	e := newEnv(t)
	plain, p := filepath.Join(t.TempDir(), "a.mp3"), filepath.Join(e.lib, "Music", "X", "Y", "1.mp3")
	e.song(plain)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("ffmpeg", "-v", "error", "-i", plain, "-f", "lavfi", "-i", "color=red:s=64x64:d=1", "-map", "0:a", "-map", "1:v",
		"-frames:v", "1", "-c:a", "copy", "-c:v", "mjpeg", "-disposition:v", "attached_pic", "-metadata", "artist=X", "-metadata", "album=Y", p).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if err := e.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a := e.albums(); len(a) != 1 || a[0].Cover != "Music/X/Y/cover.jpg" {
		t.Fatalf("%+v", a)
	}
	b, _ := os.ReadFile(filepath.Join(e.lib, "Music", "X", "Y", "cover.jpg"))
	if http.DetectContentType(b) != "image/jpeg" {
		t.Error("not a JPEG")
	}
}

func TestLookup(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const id = "48140466-cff6-3222-bd55-63c27e43190d"
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/release-group":
			asked++
			// The best score isn't the same album; the second one is.
			io.WriteString(w, `{"release-groups":[
				{"id":"00000000-0000-0000-0000-000000000000","score":100,"title":"Discovery Live","artist-credit":[{"name":"Daft Punk","artist":{"name":"Daft Punk"}}]},
				{"id":"`+id+`","score":95,"title":"Discovery","first-release-date":"2001-03-12","artist-credit":[{"name":"Daft Punk","artist":{"name":"Daft Punk"}}]}]}`)
		case r.URL.Path == "/release-group/"+id+"/front-1200":
			io.WriteString(w, "\xff\xd8\xff\xe0picture")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	e.song(filepath.Join(e.lib, "Music", "Daft Punk", "Discovery", "1.mp3"), "artist=Daft Punk", "album=Discovery (Deluxe Edition)")
	e.song(filepath.Join(e.lib, "Music", "Nobody", "Discovery", "1.mp3"), "artist=Nobody", "album=Discovery")
	if err := e.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	// While the service is down nothing is marked as looked up.
	if err := e.lookUpMissing(ctx); err == nil {
		t.Fatal("no error")
	}
	if err := e.SaveSettings(ctx, Settings{Lookup: false}); err != nil {
		t.Fatal(err)
	}
	e.mbBase, e.caaBase = srv.URL, srv.URL
	if err := e.lookUpMissing(ctx); err != nil || asked != 0 {
		t.Fatalf("asked %d times while turned off (%v)", asked, err)
	}
	e.SaveSettings(ctx, Settings{Lookup: true})
	for range 2 { // the second time there is nothing left to ask
		if err := e.lookUpMissing(ctx); err != nil {
			t.Fatal(err)
		}
	}
	a := e.albums()
	if asked != 2 || a[0].Year != 2001 || a[0].MBReleaseGroup != id || a[0].Cover != "Music/Daft Punk/Discovery/cover.jpg" {
		t.Fatalf("asked %d: %+v", asked, a[0])
	}
	if a[1].Year != 0 || a[1].Cover != "" {
		t.Fatalf("took another artist's album: %+v", a[1])
	}
	// A full scan doesn't lose what was looked up.
	if err := e.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if a := e.albums(); a[0].Year != 2001 || a[0].Cover == "" {
		t.Fatalf("%+v", a[0])
	}
}
