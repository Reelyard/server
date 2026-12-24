package music

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/reelyard/server/internal/diskfree"
	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/store"
)

// Uploads from the web page collect in a hidden folder until they are
// complete, so half of one is never imported.
const (
	uploadPrefix  = "upload-"
	uploadStale   = 24 * time.Hour
	maxZipEntries = 5000
	spaceKept     = 1 << 30 // free disk space left alone
)

var (
	batchName = regexp.MustCompile(`^[a-z0-9]{8,32}$`)
	uploadDir = regexp.MustCompile(`^upload-[a-z0-9]{8,32}$`)

	// ErrBadUpload is an upload with an unusable name or file type.
	ErrBadUpload = errors.New("only music, covers, booklets and .zip files can be added")
	// ErrNoRoom means an upload wouldn't fit on the disk.
	ErrNoRoom = errors.New("not enough free disk space for this file")
	// ErrNoFolder is a folder that isn't in the import folder.
	ErrNoFolder = errors.New("no such folder in the import folder")
)

func isUpload(name string) bool { return uploadDir.MatchString(name) }

// extraExts come along with an album: covers, booklets, lyrics, rip logs.
var extraExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true, ".pdf": true, ".txt": true,
	".lrc": true, ".cue": true, ".log": true, ".nfo": true, ".m3u": true, ".m3u8": true,
}

// partial are the names browsers and copy tools use for unfinished files.
var partial = map[string]bool{".part": true, ".crdownload": true, ".tmp": true, ".download": true, ".partial": true, ".!qb": true}

var junk = map[string]bool{"thumbs.db": true, "desktop.ini": true, ".ds_store": true}

func ext(name string) string { return strings.ToLower(path.Ext(name)) }

// SaveUpload stores one uploaded file. rel is its path in the folder the user
// picked; batch groups the files of one upload.
func (s *Service) SaveUpload(batch, rel string, r io.Reader, size int64) error {
	rel = path.Clean(strings.ReplaceAll(rel, `\`, "/"))
	if !batchName.MatchString(batch) || !filepath.IsLocal(filepath.FromSlash(rel)) || rel == "." {
		return ErrBadUpload
	}
	if !isAudio(rel) && !extraExts[ext(rel)] && ext(rel) != ".zip" {
		return ErrBadUpload
	}
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = component(p)
	}
	dst := filepath.Join(append([]string{s.o.ImportDir, "." + uploadPrefix + batch}, parts...)...)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if size > 0 && !hasRoom(filepath.Dir(dst), size) {
		return ErrNoRoom
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

// FinishUpload hands a complete upload over to be imported.
func (s *Service) FinishUpload(batch string) error {
	if !batchName.MatchString(batch) {
		return ErrBadUpload
	}
	name := uploadPrefix + batch
	if err := os.Rename(filepath.Join(s.o.ImportDir, "."+name), filepath.Join(s.o.ImportDir, name)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNoFolder
		}
		return err
	}
	s.take(name, Names{})
	return nil
}

func newBatch() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ErrNoMusic is a download without a song in it.
var ErrNoMusic = errors.New("there is no music in this download")

func hasMusic(name string) bool { return isAudio(name) || ext(name) == ".zip" }

// HasMusic reports whether any of the named files can be imported.
func HasMusic(files []string) bool { return slices.ContainsFunc(files, hasMusic) }

// AddDownload takes a finished download (a file or a folder) into the
// library. The download itself stays, so it can go on being shared: the songs
// are linked, or copied when that's not possible.
func (s *Service) AddDownload(ctx context.Context, src string) error {
	if s.ffprobe == "" {
		return ErrNoTools
	}
	fi, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("the downloaded files are missing: %w", err)
	}
	root := filepath.Dir(src)
	files := []file{{rel: filepath.Base(src), abs: src, size: fi.Size()}}
	if fi.IsDir() {
		if files, _, err = walk(ctx, root, filepath.Base(src)); err != nil {
			return err
		}
	}
	if !slices.ContainsFunc(files, func(f file) bool { return hasMusic(f.rel) }) {
		return ErrNoMusic
	}
	batch := newBatch()
	tmp := filepath.Join(s.o.ImportDir, "."+uploadPrefix+batch)
	defer os.RemoveAll(tmp) // nothing is left there once it's handed over
	for _, f := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !isAudio(f.rel) && !extraExts[ext(f.rel)] && ext(f.rel) != ".zip" {
			continue
		}
		parts := strings.Split(f.rel, "/")
		for i, p := range parts {
			parts[i] = component(p)
		}
		if _, err := importer.Place(f.abs, filepath.Join(append([]string{tmp}, parts...)...)); err != nil {
			return err
		}
	}
	return s.FinishUpload(batch)
}

// ImportAs files a folder of the import folder under names the user gave.
func (s *Service) ImportAs(folder string, n Names) error {
	folder = path.Clean(folder)
	if folder == "." {
		folder = ""
	}
	if !filepath.IsLocal(filepath.FromSlash(path.Join(".", folder))) {
		return ErrNoFolder
	}
	if fi, err := os.Stat(filepath.Join(s.o.ImportDir, filepath.FromSlash(folder))); err != nil || !fi.IsDir() {
		return ErrNoFolder
	}
	s.take(folder, n)
	return nil
}

// take marks a folder as complete, to be imported at once.
func (s *Service) take(folder string, n Names) {
	s.mu.Lock()
	s.ready[folder] = n
	s.mu.Unlock()
	poke(s.wake)
}

// folderIn is what the import folder holds for one album folder.
type folderIn struct {
	dir   string
	audio []file
	other []file
	zips  []file
	busy  bool // has unfinished files
}

func (f *folderIn) state() string {
	h := sha256.New()
	for _, set := range [][]file{f.audio, f.other, f.zips} {
		for _, x := range set {
			fmt.Fprintf(h, "%s\x00%d\x00%d\n", x.rel, x.size, x.mtime)
		}
	}
	return string(h.Sum(nil))
}

// importFolders sorts the import folder's files by album folder. Files in
// folders without music ("Artwork") go with the album above them.
func importFolders(files []file) []*folderIn {
	in := map[string]*folderIn{}
	at := func(d string) *folderIn {
		if in[d] == nil {
			in[d] = &folderIn{dir: d}
		}
		return in[d]
	}
	for _, f := range files {
		if isAudio(f.rel) {
			at(albumDir(f.rel)).audio = append(at(albumDir(f.rel)).audio, f)
		}
	}
	for _, f := range files {
		if isAudio(f.rel) {
			continue
		}
		d := albumDir(f.rel)
		if ext(f.rel) != ".zip" {
			for up := d; up != "" && up != "."; up = path.Dir(up) {
				if in[up] != nil && len(in[up].audio) > 0 {
					d = up
					break
				}
			}
		}
		g := at(d)
		switch {
		case partial[ext(f.rel)]:
			g.busy = true
		case ext(f.rel) == ".zip":
			g.zips = append(g.zips, f)
		default:
			g.other = append(g.other, f)
		}
	}
	out := make([]*folderIn, 0, len(in))
	for _, g := range in {
		if len(g.audio) > 0 || len(g.zips) > 0 || g.busy {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].dir < out[j].dir })
	return out
}

func under(dir, top string) bool { return top == "" || dir == top || strings.HasPrefix(dir, top+"/") }

// importPass files whatever in the import folder is complete: marked so, or
// unchanged since the last look.
func (s *Service) importPass(ctx context.Context) error {
	s.work.Lock()
	defer s.work.Unlock()
	s.dropStaleUploads()
	s.mu.Lock()
	ready := s.ready
	s.ready = map[string]Names{}
	s.mu.Unlock()

	files, _, err := walk(ctx, s.o.ImportDir, "")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer s.setBusy("")
	var added []string
	seen, failed := map[string]string{}, map[string]failure{}
	waiting := 0
	folders := importFolders(files)
	for i := 0; i < len(folders); i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		f := folders[i]
		state := f.state()
		names, now := ready[f.dir]
		if !now {
			for top := range ready {
				// An upload is complete with all its folders; names are for one.
				if isUpload(top) && under(f.dir, top) {
					now = true
				}
			}
		}
		if !now {
			if old, ok := s.failed[f.dir]; ok && old.state == state {
				seen[f.dir], failed[f.dir] = state, old
				continue
			}
			if f.busy || s.seen[f.dir] != state {
				seen[f.dir] = state
				waiting++
				continue
			}
		}
		s.setBusy("importing")
		var problems []Problem
		for _, z := range f.zips {
			dir, err := s.unzip(z)
			if err != nil {
				problems = append(problems, Problem{Folder: f.dir, Files: 1, Reason: fmt.Sprintf("%s: %s", path.Base(z.rel), err)})
				continue
			}
			// What came out is complete: file it in this same pass.
			more, _, err := walk(ctx, s.o.ImportDir, dir)
			if err != nil {
				return err
			}
			for _, g := range importFolders(more) {
				ready[g.dir] = Names{}
				folders = append(folders, g)
			}
		}
		if len(f.audio) > 0 {
			titles, more, err := s.importFolder(ctx, f, names)
			if err != nil {
				return err
			}
			added = append(added, titles...)
			problems = append(problems, more...)
		}
		if len(problems) > 0 {
			// What is left differs from what was there before.
			left := s.stateOf(ctx, f.dir)
			failed[f.dir] = failure{state: left, problems: problems}
			if _, again := s.failed[f.dir]; !again {
				for _, p := range problems {
					s.activity(ctx, "warn", fmt.Sprintf("Music not added from %s: %s", folderName(p.Folder), p.Reason))
				}
			}
		}
	}
	s.finishPass(seen, failed, waiting, len(added) > 0)
	return nil
}

func folderName(dir string) string {
	if parts := strings.Split(dir, "/"); isUpload(parts[0]) {
		dir = strings.Join(parts[1:], "/")
		if dir == "" {
			return "your upload"
		}
	}
	if dir == "" {
		return "the import folder"
	}
	return "“" + dir + "”"
}

func (s *Service) stateOf(ctx context.Context, dir string) string {
	files, _, err := walk(ctx, s.o.ImportDir, "")
	if err != nil {
		return ""
	}
	for _, f := range importFolders(files) {
		if f.dir == dir {
			return f.state()
		}
	}
	return ""
}

func (s *Service) finishPass(seen map[string]string, failed map[string]failure, waiting int, added bool) {
	problems := []Problem{}
	for _, f := range failed {
		problems = append(problems, f.problems...)
	}
	sort.SliceStable(problems, func(i, j int) bool { return problems[i].Folder < problems[j].Folder })
	s.mu.Lock()
	changed := waiting != s.waiting || fmt.Sprint(problems) != fmt.Sprint(s.problems)
	s.seen, s.failed, s.waiting, s.problems = seen, failed, waiting, problems
	s.mu.Unlock()
	if changed || added {
		s.changed()
	}
	if added && s.o.OnImported != nil {
		s.o.OnImported()
	}
}

// importFolder moves one folder's music into the library. It returns the
// albums that got new songs, and what couldn't be moved.
func (s *Service) importFolder(ctx context.Context, f *folderIn, names Names) (added []string, problems []Problem, err error) {
	songs := s.probe(ctx, f.audio)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	guess := namesFromDir(f.dir)
	albums, unnamed := plan(songs, names, guess)
	if n := len(unnamed); n > 0 {
		problems = append(problems, Problem{Folder: f.dir, Files: n, NeedsNames: true, Guess: guess,
			Reason: fmt.Sprintf("%s no artist or album in %s tags", count(n, "song has", "songs have"), plural(n, "its", "their"))})
	}
	broken := 0
	for _, x := range songs {
		if x.tags == nil {
			broken++
		}
	}
	if broken > 0 {
		problems = append(problems, Problem{Folder: f.dir, Files: broken,
			Reason: count(broken, "file can't be read; it may be", "files can't be read; they may be") + " damaged or incomplete"})
	}
	var last string
	for i := range albums {
		dir, moved, bad, err := s.placeAlbum(ctx, &albums[i], f)
		if err != nil {
			return added, problems, err
		}
		problems = append(problems, bad...)
		if moved > 0 {
			a := albums[i]
			added = append(added, a.title)
			last = dir
			s.activity(ctx, "info", fmt.Sprintf("Added %s by %s to the music library (%s)", a.title, a.artist, count(moved, "song", "songs")))
		} else if len(bad) == 0 {
			last = dir // all of it was there already
		}
	}
	// Booklets and the rest go with the album when it is clear which one.
	if len(albums) == 1 && len(problems) == 0 && f.dir != "" {
		s.moveExtras(f, last)
	}
	if len(added) > 0 || len(problems) == 0 {
		for _, a := range albums {
			if err := s.index(ctx, a.dir); err != nil {
				return added, problems, err
			}
		}
	}
	s.tidy(f)
	return added, problems, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func count(n int, one, many string) string { return fmt.Sprintf("%d %s", n, plural(n, one, many)) }

// placeAlbum moves an album's songs to its library folder.
func (s *Service) placeAlbum(ctx context.Context, a *album, f *folderIn) (dir string, moved int, problems []Problem, err error) {
	dir = AlbumPath(a.artist, a.title, a.year)
	have := map[[2]int]store.MusicTrack{}
	known, err := s.o.Store.ListMusicAlbums(ctx)
	if err != nil {
		return "", 0, nil, err
	}
	for _, k := range known {
		// The same album, in the folder it already has. Another year is
		// another edition.
		if store.MusicKey(k.Artist) != store.MusicKey(a.artist) || store.MusicKey(k.Title) != store.MusicKey(a.title) ||
			(k.Year != a.year && k.Year != 0 && a.year != 0) {
			continue
		}
		dir = k.Dir
		tracks, err := s.o.Store.ListMusicTracks(ctx, k.ID)
		if err != nil {
			return "", 0, nil, err
		}
		for _, t := range tracks {
			if t.Track > 0 {
				have[[2]int{max(t.Disc, 1), t.Track}] = t
			}
		}
		break
	}
	a.dir = dir
	lib := func(rel string) string { return filepath.Join(s.o.LibraryDir, filepath.FromSlash(rel)) }
	multi := a.multiDisc()
	owned, other := 0, map[string]int{}
	for _, x := range a.songs {
		if ctx.Err() != nil {
			return dir, moved, problems, ctx.Err()
		}
		rel := path.Join(dir, TrackName(x.disc, x.track, multi, x.title, path.Ext(x.rel)))
		if t, ok := have[[2]int{max(x.disc, 1), x.track}]; ok && x.track > 0 {
			if _, serr := os.Stat(lib(t.Path)); serr == nil {
				rel = t.Path
			}
		}
		if _, serr := os.Lstat(lib(rel)); serr == nil {
			if !sameContents(x.abs, lib(rel)) {
				owned++
				continue
			}
			// The very same file is in the library: this one isn't needed.
			if err := os.Remove(x.abs); err != nil {
				other[reason(err)]++
			}
			continue
		}
		if err := move(x.abs, lib(rel)); err != nil {
			s.o.Log.Warn("music: move into library", "file", x.rel, "err", err)
			other[reason(err)]++
			continue
		}
		moved++
		lyrics := strings.TrimSuffix(x.abs, filepath.Ext(x.abs)) + ".lrc"
		if _, serr := os.Stat(lyrics); serr == nil {
			_ = move(lyrics, lib(strings.TrimSuffix(rel, path.Ext(rel))+".lrc"))
		}
	}
	if owned > 0 {
		problems = append(problems, Problem{Folder: f.dir, Files: owned,
			Reason: fmt.Sprintf("the library already has a different version of %s from %s by %s; delete one of the two", count(owned, "song", "songs"), a.title, a.artist)})
	}
	for r, n := range other {
		problems = append(problems, Problem{Folder: f.dir, Files: n, Reason: count(n, "song", "songs") + " couldn't be moved: " + r})
	}
	return dir, moved, problems, nil
}

func reason(err error) string {
	var pe *os.PathError
	var le *os.LinkError
	switch {
	case errors.Is(err, importer.ErrNoRoom), errors.Is(err, importer.ErrExists):
		return err.Error()
	case errors.Is(err, os.ErrPermission):
		return "Reelyard isn't allowed to change those files"
	case errors.As(err, &pe):
		return pe.Err.Error()
	case errors.As(err, &le):
		return le.Err.Error()
	}
	return err.Error()
}

// move puts src at dst, which mustn't exist, and removes src once dst is
// complete.
func move(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return importer.ErrExists
	}
	if _, err := importer.Place(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

func sameContents(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	if err1 != nil || err2 != nil || x.Size() != y.Size() {
		return false
	}
	if os.SameFile(x, y) {
		return true
	}
	p, err1 := hashFile(a)
	q, err2 := hashFile(b)
	return err1 == nil && err2 == nil && bytes.Equal(p, q)
}

func hashFile(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return h.Sum(nil), err
}

// moveExtras brings covers, booklets and logs along. What can't go (another
// file has the name) stays in the import folder.
func (s *Service) moveExtras(f *folderIn, dir string) {
	if dir == "" {
		return
	}
	dst := filepath.Join(s.o.LibraryDir, filepath.FromSlash(dir))
	var pictures []file
	named := false
	for _, x := range f.other {
		if e := ext(x.rel); e == ".jpg" || e == ".jpeg" || e == ".png" || e == ".webp" {
			pictures = append(pictures, x)
			named = named || coverRank(x.rel) >= 0
		}
	}
	for _, x := range f.other {
		if !extraExts[ext(x.rel)] {
			continue
		}
		name := component(path.Base(x.rel))
		if len(pictures) == 1 && !named && x.rel == pictures[0].rel {
			name = "cover" + ext(x.rel) // the only picture is the cover
		}
		if _, err := os.Stat(x.abs); err != nil {
			continue // lyrics that went with their song
		}
		to := filepath.Join(dst, name)
		if sameContents(x.abs, to) {
			_ = os.Remove(x.abs)
		} else if err := move(x.abs, to); err != nil {
			s.o.Log.Debug("music: move extra", "file", x.rel, "err", err)
		}
	}
}

// tidy removes the folders an album leaves empty.
func (s *Service) tidy(f *folderIn) {
	dirs := map[string]bool{}
	for _, set := range [][]file{f.audio, f.other} {
		for _, x := range set {
			for d := path.Dir(x.rel); d != "."; d = path.Dir(d) {
				dirs[d] = true
			}
		}
	}
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	// Deepest first.
	sort.Slice(list, func(i, j int) bool { return strings.Count(list[i], "/") > strings.Count(list[j], "/") })
	for _, d := range list {
		full := filepath.Join(s.o.ImportDir, filepath.FromSlash(d))
		entries, err := os.ReadDir(full)
		if err != nil {
			continue
		}
		empty := true
		for _, e := range entries {
			empty = empty && junk[strings.ToLower(e.Name())]
		}
		if !empty {
			continue
		}
		for _, e := range entries {
			_ = os.Remove(filepath.Join(full, e.Name()))
		}
		_ = os.Remove(full) // only works when empty
	}
}

// unzip unpacks a store's .zip next to itself and removes it. It returns the
// new folder, relative to the import folder.
func (s *Service) unzip(z file) (string, error) {
	r, err := zip.OpenReader(z.abs)
	if err != nil {
		return "", errors.New("this .zip is damaged or incomplete")
	}
	defer r.Close()
	if len(r.File) > maxZipEntries {
		return "", fmt.Errorf("this .zip has over %d files", maxZipEntries)
	}
	var need int64
	music := false
	for _, e := range r.File {
		if e.UncompressedSize64 > 1<<40 {
			return "", errors.New("this .zip is damaged")
		}
		need += int64(e.UncompressedSize64)
		music = music || isAudio(e.Name)
	}
	if !music {
		return "", errors.New("there is no music in this .zip")
	}
	parent := filepath.Dir(z.abs)
	if !hasRoom(parent, need) {
		return "", errors.New("not enough free disk space to unpack it")
	}
	tmp, err := os.MkdirTemp(parent, ".unzip-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	_ = os.Chmod(tmp, 0o755)
	for _, e := range r.File {
		name := path.Clean(strings.ReplaceAll(strings.ToValidUTF8(e.Name, "_"), `\`, "/"))
		if e.Mode().IsDir() || !e.Mode().IsRegular() || strings.HasPrefix(name, "__MACOSX/") || junk[strings.ToLower(path.Base(name))] {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return "", errors.New("this .zip has files with unsafe names")
		}
		parts := strings.Split(name, "/")
		for i, p := range parts {
			parts[i] = component(p)
		}
		if err := extract(e, filepath.Join(append([]string{tmp}, parts...)...)); err != nil {
			return "", fmt.Errorf("couldn't unpack it: %s", reason(err))
		}
	}
	base := component(strings.TrimSuffix(filepath.Base(z.abs), filepath.Ext(z.abs)))
	dst := filepath.Join(parent, base)
	for i := 2; ; i++ {
		if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
			break
		}
		dst = filepath.Join(parent, fmt.Sprintf("%s [%d]", base, i))
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	r.Close()
	if err := os.Remove(z.abs); err != nil {
		// Keeping both would unpack it again and again.
		os.RemoveAll(dst)
		return "", errors.New("Reelyard isn't allowed to remove it after unpacking")
	}
	rel, err := filepath.Rel(s.o.ImportDir, dst)
	return filepath.ToSlash(rel), err
}

func extract(e *zip.File, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := e.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	// Never more than the size the free space was checked for.
	n, err := io.Copy(out, io.LimitReader(in, int64(e.UncompressedSize64)+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != int64(e.UncompressedSize64) {
		err = errors.New("a file in it has the wrong size")
	}
	return err
}

func hasRoom(dir string, need int64) bool {
	free, err := diskfree.Free(dir)
	return err != nil || uint64(need)+spaceKept <= free
}

// dropStaleUploads removes uploads that were never finished.
func (s *Service) dropStaleUploads() {
	entries, _ := os.ReadDir(s.o.ImportDir)
	for _, e := range entries {
		if !e.IsDir() || !isUpload(strings.TrimPrefix(e.Name(), ".")) || !strings.HasPrefix(e.Name(), ".") {
			continue
		}
		newest := time.Time{}
		dir := filepath.Join(s.o.ImportDir, e.Name())
		_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
			if err == nil {
				if fi, ierr := d.Info(); ierr == nil && fi.ModTime().After(newest) {
					newest = fi.ModTime()
				}
			}
			return nil
		})
		if time.Since(newest) > uploadStale {
			_ = os.RemoveAll(dir)
		}
	}
}
