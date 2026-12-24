package music

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/reelyard/server/internal/events"
	"github.com/reelyard/server/internal/importer"
)

// The Internet Archive has a lot that people uploaded without asking the
// artist. Only the collections meant for sharing are offered: concerts of
// bands that allow it, netlabels that give their music away, and records old
// enough to be in the public domain.

const (
	fetchesKey     = "music_fetches"
	archiveResults = 50
	archivePrefix  = ".archive-"
	fetchTries     = 3
	fetchStall     = time.Minute // a connection that sends nothing for so long is dropped
	maxPictures    = 5
	publicAfter    = 101 // years until a US recording is in the public domain
)

// Formats an album can be fetched in.
const (
	FormatFLAC = "flac"
	FormatMP3  = "mp3"
)

// archiveFormats are the Archive's names for them, preferred first.
var archiveFormats = map[string][]string{
	FormatFLAC: {"Flac", "24bit Flac"},
	FormatMP3:  {"VBR MP3", "320Kbps MP3", "256Kbps MP3", "192Kbps MP3", "160Kbps MP3", "128Kbps MP3", "MP3", "64Kbps MP3"},
}

var (
	// ErrNotOffered is an Archive item that can't be downloaded here.
	ErrNotOffered = errors.New("this album can't be downloaded from the Internet Archive")
	// ErrArchive means the Archive didn't answer properly.
	ErrArchive = errors.New("the Internet Archive isn't answering; try again in a while")
	// ErrNoTools means songs can't be read.
	ErrNoTools = errors.New("the music library needs ffmpeg (with ffprobe)")

	archiveID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,150}$`)
	discTrack = regexp.MustCompile(`(?i)d(\d{1,2})[ _.-]?t(\d{1,3})`)
)

// ArchiveAlbum is an album found on the Internet Archive.
type ArchiveAlbum struct {
	ID      string   `json:"id"`
	Artist  string   `json:"artist"`
	Title   string   `json:"title"`
	Date    string   `json:"date,omitempty"`
	Kind    string   `json:"kind"` // concert | netlabel | record
	Formats []string `json:"formats"`
	URL     string   `json:"url"`
}

// Fetch is an album being downloaded from the Internet Archive.
type Fetch struct {
	ID     string `json:"id"`
	Format string `json:"format"`
	Artist string `json:"artist"`
	Title  string `json:"title"`
	State  string `json:"state"` // waiting | downloading | failed
	Error  string `json:"error,omitempty"`
	Size   int64  `json:"size"`
	Done   int64  `json:"done"`
}

// texts is a field the Archive gives as one value or as a list.
type texts []string

func (t *texts) UnmarshalJSON(b []byte) error {
	var list []any
	if json.Unmarshal(b, &list) != nil {
		var one any
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		list = []any{one}
	}
	*t = nil
	for _, v := range list {
		if v != nil {
			*t = append(*t, strings.TrimSpace(fmt.Sprint(v)))
		}
	}
	return nil
}

func (t texts) first() string {
	if len(t) == 0 {
		return ""
	}
	return t[0]
}

type archiveInfo struct {
	ID         string `json:"identifier"`
	Title      texts  `json:"title"`
	Creator    texts  `json:"creator"`
	Date       texts  `json:"date"`
	Collection texts  `json:"collection"`
	Restricted texts  `json:"access-restricted-item"`
	Format     texts  `json:"format"`
}

func lastPublicYear() int { return time.Now().Year() - publicAfter }

// kind is which of the offered collections an item is in ("" for none).
func (a *archiveInfo) kind() string {
	if a.Restricted.first() == "true" || slices.Contains(a.Collection, "stream_only") {
		return ""
	}
	switch {
	case slices.Contains(a.Collection, "etree"):
		return "concert"
	case slices.Contains(a.Collection, "netlabels"):
		return "netlabel"
	case slices.Contains(a.Collection, "78rpm"):
		if y := importer.YearFrom(a.Date.first()); y > 0 && y <= lastPublicYear() {
			return "record"
		}
	}
	return ""
}

func (a *archiveInfo) artist() string { return strings.Join(a.Creator, ", ") }

// album is the title without the artist in front ("X Live at Y") or a
// label's catalog number ("[ABC012]").
func (a *archiveInfo) album() string {
	t := a.Title.first()
	if bare := strings.TrimSpace(brackets.ReplaceAllString(t, " ")); bare != "" {
		t = bare
	}
	if artist := a.artist(); artist != "" && len(t) > len(artist) && strings.EqualFold(t[:len(artist)], artist) {
		if rest := strings.TrimLeft(t[len(artist):], " -:–"); rest != "" && rest != t[len(artist):] {
			return rest
		}
	}
	return t
}

func (a *archiveInfo) formats() []string {
	out := []string{}
	for _, f := range []string{FormatFLAC, FormatMP3} {
		if slices.ContainsFunc(archiveFormats[f], func(n string) bool { return slices.Contains(a.Format, n) }) {
			out = append(out, f)
		}
	}
	return out
}

// archiveQuery finds items that have every word in their artist, title or
// date ("" when there is no word).
func archiveQuery(q string) string {
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) == 0 {
		return ""
	}
	if len(words) > 12 {
		words = words[:12]
	}
	out := fmt.Sprintf("(collection:etree OR collection:netlabels OR (collection:78rpm AND year:[1890 TO %d]))"+
		" AND NOT access-restricted-item:true AND NOT collection:stream_only AND (format:flac OR format:mp3)", lastPublicYear())
	for _, w := range words {
		out += fmt.Sprintf(` AND (title:"%[1]s" OR creator:"%[1]s"`, w)
		if y, err := strconv.Atoi(w); err == nil && y >= 1890 && y < 2100 {
			out += fmt.Sprintf(" OR year:%d", y)
		}
		out += ")"
	}
	return out
}

// agentName is Reelyard's name without the contact MusicBrainz asks for.
func (s *Service) agentName() string {
	name, _, _ := strings.Cut(s.o.UserAgent, " ")
	return name
}

func (s *Service) getArchive(ctx context.Context, p string, limit int64) ([]byte, error) {
	b, err := s.getAs(ctx, s.agentName(), s.archiveBase+p, limit)
	if err != nil {
		return nil, fmt.Errorf("%w (%w)", ErrArchive, err)
	}
	return b, nil
}

// SearchArchive looks for albums on the Internet Archive, most downloaded
// first. total counts all matches, also the ones left out.
func (s *Service) SearchArchive(ctx context.Context, q string) (albums []ArchiveAlbum, total int, err error) {
	albums = []ArchiveAlbum{}
	query := archiveQuery(q)
	if query == "" {
		return albums, 0, nil
	}
	v := url.Values{"q": {query}, "output": {"json"}, "rows": {strconv.Itoa(archiveResults)}, "sort[]": {"downloads desc"},
		"fl[]": {"identifier", "title", "creator", "date", "collection", "format", "access-restricted-item"}}
	b, err := s.getArchive(ctx, "/advancedsearch.php?"+v.Encode(), 16<<20)
	if err != nil {
		return nil, 0, err
	}
	var body struct {
		Response *struct {
			Total int           `json:"numFound"`
			Docs  []archiveInfo `json:"docs"`
		} `json:"response"`
	}
	if err := json.Unmarshal(b, &body); err != nil || body.Response == nil {
		return nil, 0, ErrArchive
	}
	for _, d := range body.Response.Docs {
		kind, formats := d.kind(), d.formats()
		if kind == "" || len(formats) == 0 || !archiveID.MatchString(d.ID) {
			continue
		}
		date, _, _ := strings.Cut(d.Date.first(), "T")
		if strings.HasSuffix(date, "-01-01") {
			date = date[:4] // only the year is known
		}
		albums = append(albums, ArchiveAlbum{ID: d.ID, Artist: d.artist(), Title: d.album(), Date: date, Kind: kind, Formats: formats,
			URL: "https://archive.org/details/" + d.ID})
	}
	return albums, body.Response.Total, nil
}

// FetchArchive queues an album for download, or tries a failed one again.
func (s *Service) FetchArchive(ctx context.Context, f Fetch) error {
	if !archiveID.MatchString(f.ID) || archiveFormats[f.Format] == nil {
		return ErrNotOffered
	}
	if s.ffprobe == "" {
		return ErrNoTools
	}
	s.mu.Lock()
	i := slices.IndexFunc(s.fetches, func(x *Fetch) bool { return x.ID == f.ID })
	switch {
	case i < 0:
		if f.Title == "" {
			f.Title = f.ID
		}
		s.fetches = append(s.fetches, &Fetch{ID: f.ID, Format: f.Format, Artist: f.Artist, Title: f.Title, State: "waiting"})
	case s.fetches[i].State == "failed":
		s.fetches[i].State, s.fetches[i].Error, s.fetches[i].Format = "waiting", "", f.Format
	}
	s.mu.Unlock()
	s.fetchesChanged(ctx, true)
	poke(s.fetchWake)
	return nil
}

// CancelFetch stops a download from the Archive and forgets it.
func (s *Service) CancelFetch(ctx context.Context, id string) {
	s.mu.Lock()
	for i, f := range s.fetches {
		if f.ID == id {
			if f.State == "downloading" && s.stopFetch != nil {
				s.stopFetch() // the downloader cleans up
			} else {
				_ = os.RemoveAll(s.fetchDir(id))
			}
			s.fetches = slices.Delete(s.fetches, i, i+1)
			break
		}
	}
	s.mu.Unlock()
	s.fetchesChanged(ctx, true)
}

func (s *Service) fetchDir(id string) string { return filepath.Join(s.o.ImportDir, archivePrefix+id) }

// fetchList copies the list. Caller holds s.mu.
func (s *Service) fetchList() []Fetch {
	out := make([]Fetch, len(s.fetches))
	for i, f := range s.fetches {
		out[i] = *f
	}
	return out
}

// fetchesChanged tells open pages, and saves the list so it survives a
// restart.
func (s *Service) fetchesChanged(ctx context.Context, save bool) {
	s.mu.Lock()
	list := s.fetchList()
	s.mu.Unlock()
	if save {
		if err := s.o.Store.SetSetting(ctx, fetchesKey, list); err != nil && ctx.Err() == nil {
			s.o.Log.Warn("music: save the download list", "err", err)
		}
	}
	if s.o.Bus != nil {
		s.o.Bus.Publish(events.Event{Type: "music-fetches", Data: list})
	}
}

// runFetches downloads queued albums one after another.
func (s *Service) runFetches(ctx context.Context) {
	var saved []Fetch
	_ = s.o.Store.GetSetting(ctx, fetchesKey, &saved)
	s.mu.Lock()
	for _, f := range saved {
		if !slices.ContainsFunc(s.fetches, func(x *Fetch) bool { return x.ID == f.ID }) {
			if f.State == "downloading" {
				f.State = "waiting"
			}
			s.fetches = append(s.fetches, &f)
		}
	}
	s.mu.Unlock()
	for ctx.Err() == nil {
		s.mu.Lock()
		var next *Fetch
		fctx, stop := context.WithCancel(ctx)
		if i := slices.IndexFunc(s.fetches, func(f *Fetch) bool { return f.State == "waiting" }); i >= 0 {
			next = s.fetches[i]
			next.State, next.Done = "downloading", 0
			s.stopFetch = stop
		}
		s.mu.Unlock()
		if next == nil {
			stop()
			select {
			case <-ctx.Done():
			case <-s.fetchWake:
			}
			continue
		}
		s.fetchesChanged(ctx, true)
		err := s.fetch(fctx, next)
		cancelled := fctx.Err() != nil
		stop()
		if ctx.Err() != nil {
			return // what's there already is used after the restart
		}
		s.mu.Lock()
		s.stopFetch = nil
		switch {
		case cancelled:
			_ = os.RemoveAll(s.fetchDir(next.ID))
		case err != nil:
			next.State, next.Error = "failed", fetchReason(err)
		default:
			s.fetches = slices.DeleteFunc(s.fetches, func(f *Fetch) bool { return f == next })
		}
		s.mu.Unlock()
		if err != nil && !cancelled {
			s.o.Log.Warn("music: Internet Archive download", "item", next.ID, "err", err)
			s.activity(ctx, "warn", fmt.Sprintf("Couldn't download %s from the Internet Archive: %s", next.Title, fetchReason(err)))
		}
		s.fetchesChanged(ctx, true)
	}
}

func fetchReason(err error) string {
	switch {
	case errors.Is(err, ErrNotOffered), errors.Is(err, ErrNoRoom):
		return err.Error()
	case errors.Is(err, ErrArchive):
		return ErrArchive.Error()
	}
	return reason(err)
}

type archiveFile struct {
	Name     string `json:"name"`
	Source   string `json:"source"`
	Original texts  `json:"original"`
	Format   string `json:"format"`
	Size     texts  `json:"size"`
	MD5      string `json:"md5"`
	Title    texts  `json:"title"`
	Track    texts  `json:"track"`
	Private  texts  `json:"private"`
}

func (f *archiveFile) size() int64 {
	n, _ := strconv.ParseInt(f.Size.first(), 10, 64)
	return max(n, 0)
}

type wanted struct {
	archiveFile
	as string // its name in the import folder
}

// pickSongs chooses one format for all songs, the one most of them have, and
// names the files so that songs without tags get their number and title.
func pickSongs(files []archiveFile, format string) []wanted {
	var songs []archiveFile
	byName := map[string]archiveFile{}
	for _, f := range files {
		byName[f.Name] = f
	}
	for _, name := range archiveFormats[format] {
		var set []archiveFile
		for _, f := range files {
			if f.Format == name && f.Private.first() != "true" && isAudio(f.Name) {
				set = append(set, f)
			}
		}
		if len(set) > len(songs) {
			songs = set
		}
	}
	sort.Slice(songs, func(i, j int) bool { return songs[i].Name < songs[j].Name })
	type no struct{ disc, track int }
	number := func(read func(archiveFile) no) []no {
		out, seen := make([]no, len(songs)), map[no]bool{}
		for i, f := range songs {
			n := read(f)
			if n.track <= 0 || seen[n] {
				return nil // missing or repeated: these numbers aren't usable
			}
			seen[n], out[i] = true, n
		}
		return out
	}
	info := func(f archiveFile, field func(archiveFile) texts) string {
		return pick(field(f).first(), field(byName[f.Original.first()]).first())
	}
	nos := number(func(f archiveFile) no {
		m := discTrack.FindStringSubmatch(path.Base(f.Name))
		if m == nil {
			return no{}
		}
		return no{atoi(m[1]), atoi(m[2])}
	})
	if nos == nil {
		nos = number(func(f archiveFile) no {
			t, _, _ := strings.Cut(info(f, func(x archiveFile) texts { return x.Track }), "/")
			n, _ := strconv.Atoi(strings.TrimSpace(t))
			return no{0, n}
		})
	}
	multi := false
	for _, n := range nos {
		multi = multi || n.disc > 1
	}
	out := make([]wanted, len(songs))
	for i, f := range songs {
		n := no{0, i + 1}
		if nos != nil {
			n = nos[i]
		}
		title := info(f, func(x archiveFile) texts { return x.Title })
		if title == "" {
			title = strings.TrimSuffix(path.Base(f.Name), path.Ext(f.Name))
		}
		out[i] = wanted{f, TrackName(n.disc, n.track, multi, title, path.Ext(f.Name))}
	}
	return out
}

// pickPictures are the covers someone uploaded with the songs.
func pickPictures(files []archiveFile) []wanted {
	var out []wanted
	for _, f := range files {
		e := ext(f.Name)
		if f.Source != "original" || (e != ".jpg" && e != ".jpeg" && e != ".png") || strings.HasPrefix(path.Base(f.Name), "__ia") ||
			f.Private.first() == "true" || f.size() == 0 || f.size() > maxCover {
			continue
		}
		if out = append(out, wanted{f, component(path.Base(f.Name))}); len(out) == maxPictures {
			break
		}
	}
	return out
}

// fetch downloads one album and has it imported.
func (s *Service) fetch(ctx context.Context, f *Fetch) error {
	b, err := s.getArchive(ctx, "/metadata/"+f.ID, 32<<20)
	if err != nil {
		return err
	}
	var item struct {
		Dark  bool          `json:"is_dark"`
		Info  archiveInfo   `json:"metadata"`
		Files []archiveFile `json:"files"`
	}
	if err := json.Unmarshal(b, &item); err != nil {
		return fmt.Errorf("%w (%w)", ErrArchive, err)
	}
	songs := pickSongs(item.Files, f.Format)
	if item.Dark || item.Info.kind() == "" || len(songs) == 0 {
		return ErrNotOffered
	}
	files := append(songs, pickPictures(item.Files)...)
	var size int64
	for _, x := range files {
		size += x.size()
	}
	names := Names{Artist: item.Info.artist(), Album: item.Info.album(), Year: importer.YearFrom(item.Info.Date.first())}
	s.mu.Lock()
	f.Size, f.Title = size, names.Album
	if names.Artist != "" {
		f.Artist = names.Artist
	}
	s.mu.Unlock()

	dir := s.fetchDir(f.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if !hasRoom(dir, size) {
		return ErrNoRoom
	}
	last := time.Now()
	progress := func(done int64) {
		s.mu.Lock()
		f.Done = done
		s.mu.Unlock()
		if time.Since(last) >= time.Second {
			last = time.Now()
			s.fetchesChanged(ctx, false)
		}
	}
	var done int64
	keep := map[string]bool{}
	for _, x := range files {
		if keep[strings.ToLower(x.as)] {
			continue // two pictures with one name
		}
		keep[strings.ToLower(x.as)] = true
		if err := s.fetchFile(ctx, f.ID, x, filepath.Join(dir, x.as), func(n int64) { progress(done + n) }); err != nil {
			return err
		}
		done += x.size()
		progress(done)
	}
	// Leftovers of an earlier try in another format.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !keep[strings.ToLower(e.Name())] {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}

	// In a folder that says what it is, in case Reelyard stops before the
	// import.
	name := names.Album
	if names.Artist != "" {
		name = names.Artist + " - " + name
	}
	if names.Year > 0 {
		name = fmt.Sprintf("%s (%d)", name, names.Year)
	}
	name = component(name)
	batch := newBatch()
	tmp := filepath.Join(s.o.ImportDir, "."+uploadPrefix+batch)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	if ctx.Err() != nil {
		os.Remove(tmp)
		return ctx.Err()
	}
	if err := os.Rename(dir, filepath.Join(tmp, name)); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(s.o.ImportDir, uploadPrefix+batch)); err != nil {
		return err
	}
	s.take(uploadPrefix+batch+"/"+name, names)
	return nil
}

// fetchFile downloads one file, unless an earlier try did.
func (s *Service) fetchFile(ctx context.Context, item string, x wanted, dst string, progress func(int64)) error {
	if fi, err := os.Stat(dst); err == nil && x.size() > 0 && fi.Size() == x.size() {
		return nil
	}
	parts := strings.Split(x.Name, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	u := s.archiveBase + "/download/" + item + "/" + strings.Join(parts, "/")
	var err error
	for try := range fetchTries {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try) * s.retryWait):
			}
		}
		if err = s.fetchOnce(ctx, u, x, dst, progress); err == nil || !errors.Is(err, ErrArchive) {
			return err
		}
	}
	return err
}

type meter struct {
	n     int64
	limit int64
	each  func(int64)
}

func (m *meter) Write(b []byte) (int, error) {
	if m.n += int64(len(b)); m.limit > 0 && m.n > m.limit {
		return 0, fmt.Errorf("%w (a file is bigger than it should be)", ErrArchive)
	}
	m.each(m.n)
	return len(b), nil
}

func (s *Service) fetchOnce(ctx context.Context, u string, x wanted, dst string, progress func(int64)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stall := time.AfterFunc(fetchStall, cancel)
	defer stall.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", s.agentName())
	resp, err := s.fetchHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%w (%w)", ErrArchive, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return ErrNotOffered
	default:
		return fmt.Errorf("%w (%w)", ErrArchive, httpStatus(resp.StatusCode))
	}
	part := dst + ".part"
	out, err := os.Create(part)
	if err != nil {
		return err
	}
	defer os.Remove(part)
	sum := md5.New() // the checksum the Archive publishes
	m := &meter{limit: x.size(), each: func(n int64) {
		stall.Reset(fetchStall)
		progress(n)
	}}
	disk := &diskWriter{w: out}
	_, err = io.Copy(io.MultiWriter(m, disk, sum), resp.Body)
	if cerr := out.Close(); err == nil && cerr != nil {
		return cerr
	}
	switch {
	case disk.err != nil:
		return disk.err
	case err != nil && !errors.Is(err, ErrArchive):
		return fmt.Errorf("%w (%w)", ErrArchive, err)
	case err != nil:
		return err
	case x.MD5 != "" && !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), x.MD5):
		return fmt.Errorf("%w (%s arrived damaged)", ErrArchive, x.Name)
	}
	return os.Rename(part, dst)
}

// diskWriter remembers write errors, to tell them from network ones.
type diskWriter struct {
	w   io.Writer
	err error
}

func (d *diskWriter) Write(b []byte) (int, error) {
	n, err := d.w.Write(b)
	d.err = err
	return n, err
}
