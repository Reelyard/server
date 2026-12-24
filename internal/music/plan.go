package music

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/store"
)

// Folder is the music folder's name in the library.
const Folder = "Music"

const variousArtists = "Various Artists"

// Names are an album's names, given by the user or read from a folder name.
type Names struct {
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Year   int    `json:"year"`
}

// file is a file found on disk. rel uses '/' and is relative to the folder
// that was walked.
type file struct {
	rel   string
	abs   string
	size  int64
	mtime int64
}

// song is a music file with its tags. tags is nil when it can't be read.
type song struct {
	file
	tags *Tags

	title       string
	artist      string
	disc, track int
}

// album is a set of songs that belong together.
type album struct {
	artist, title string
	year          int
	releaseGroup  string
	songs         []song
	dir           string // its library folder, once placed
}

func (a *album) multiDisc() bool {
	for _, s := range a.songs {
		if s.disc > 1 || s.tags.Discs > 1 {
			return true
		}
	}
	return false
}

var (
	discDir  = regexp.MustCompile(`(?i)^(?:cd|dis[ck]|disco)[ _.-]*(\d{1,2})\b`)
	brackets = regexp.MustCompile(`\s*(?:\[[^\]]*\]|\{[^}]*\})\s*`)
	yearTail = regexp.MustCompile(`\s*\(((?:19|20)\d\d)\)\s*$`)
	fileNo   = regexp.MustCompile(`^(?:(\d)[-.])?(\d{1,3})(?:\s*[._-]\s*|\s+)(.+)$`)
	featured = regexp.MustCompile(`(?i)\s*[(\[]?\b(?:feat\.?|ft\.|featuring)\s.*$`)
)

// albumDir is the folder a file's album is in: the file's own, or the one
// above for "CD 1", "Disc 2" and so on.
func albumDir(rel string) string {
	d := path.Dir(rel)
	if d == "." {
		return ""
	}
	if up := path.Dir(d); up != "." && discDir.MatchString(path.Base(d)) {
		return up
	}
	return d
}

// namesFromDir reads "Artist - Album (2001) [FLAC]", or Artist/Album.
func namesFromDir(dir string) Names {
	parts := strings.Split(dir, "/")
	if isUpload(parts[0]) {
		parts = parts[1:]
	}
	if len(parts) == 0 || parts[0] == "" {
		return Names{}
	}
	var n Names
	base := strings.TrimSpace(brackets.ReplaceAllString(parts[len(parts)-1], " "))
	if m := yearTail.FindStringSubmatch(base); m != nil {
		n.Year = atoi(m[1])
		base = strings.TrimSpace(yearTail.ReplaceAllString(base, ""))
	}
	if artist, title, ok := strings.Cut(base, " - "); ok {
		n.Artist, n.Album = strings.TrimSpace(artist), strings.TrimSpace(title)
	} else {
		n.Album = base
		if len(parts) > 1 {
			n.Artist = strings.TrimSpace(parts[len(parts)-2])
		}
	}
	return n
}

func mainArtist(s string) string {
	if m := strings.TrimSpace(featured.ReplaceAllString(s, "")); m != "" {
		return m
	}
	return s
}

// plan sorts one folder's songs into albums. Names in force win over the
// tags; those in guess only fill in missing ones. Songs whose artist or album
// can't be told come back in unnamed.
func plan(songs []song, force, guess Names) (albums []album, unnamed []song) {
	byAlbum := map[string][]song{}
	var order []string
	for _, s := range songs {
		if s.tags == nil {
			continue
		}
		title := pick(force.Album, s.tags.Album, guess.Album)
		if title == "" {
			unnamed = append(unnamed, s)
			continue
		}
		s.fill()
		k := store.MusicKey(title)
		if _, ok := byAlbum[k]; !ok {
			order = append(order, k)
		}
		byAlbum[k] = append(byAlbum[k], s)
	}
	for _, k := range order {
		for _, set := range splitByArtist(byAlbum[k], force.Artist != "") {
			artist := pick(force.Artist, albumArtist(set), guess.Artist)
			if artist == "" {
				unnamed = append(unnamed, set...)
				continue
			}
			a := album{artist: artist, title: pick(force.Album, set[0].tags.Album, guess.Album), songs: set, year: force.Year}
			for _, s := range set {
				if a.releaseGroup == "" {
					a.releaseGroup = s.tags.ReleaseGroup
				}
			}
			if a.year == 0 {
				a.year = commonYear(set)
			}
			if a.year == 0 {
				a.year = guess.Year
			}
			for i := range a.songs {
				if a.songs[i].artist == "" {
					a.songs[i].artist = artist
				}
			}
			albums = append(albums, a)
		}
	}
	return albums, unnamed
}

// fill sets the song's title and numbers from its tags, else its file name.
func (s *song) fill() {
	s.title, s.artist, s.disc, s.track = s.tags.Title, s.tags.Artist, s.tags.Disc, s.tags.Track
	name := strings.TrimSuffix(path.Base(s.rel), path.Ext(s.rel))
	if m := fileNo.FindStringSubmatch(name); m != nil {
		if s.track == 0 {
			s.track = atoi(m[2])
		}
		// "2-01 - Title" is how the library keeps a disc the tags don't name.
		if s.disc == 0 && s.track == atoi(m[2]) {
			s.disc = atoi(m[1])
		}
		name = m[3]
	}
	if s.title == "" {
		s.title = strings.TrimSpace(name)
	}
	if s.disc == 0 {
		if m := discDir.FindStringSubmatch(path.Base(path.Dir(s.rel))); m != nil {
			s.disc = atoi(m[1])
		}
	}
}

// splitByArtist separates albums that share a title ("Greatest Hits"): by
// album artist, or, without one, by artist when track numbers repeat.
func splitByArtist(songs []song, sameArtist bool) [][]song {
	if sameArtist {
		return [][]song{songs}
	}
	by := func(name func(song) string) [][]song {
		sets := map[string][]song{}
		var order []string
		for _, s := range songs {
			k := store.MusicKey(name(s))
			if _, ok := sets[k]; !ok {
				order = append(order, k)
			}
			sets[k] = append(sets[k], s)
		}
		out := make([][]song, 0, len(order))
		for _, k := range order {
			out = append(out, sets[k])
		}
		return out
	}
	artists := map[string]bool{}
	for _, s := range songs {
		if s.tags.AlbumArtist != "" {
			artists[store.MusicKey(s.tags.AlbumArtist)] = true
		}
	}
	switch {
	case len(artists) == 1:
		return [][]song{songs}
	case len(artists) > 1:
		return by(func(s song) string { return pick(s.tags.AlbumArtist, mainArtist(s.tags.Artist)) })
	}
	seen := map[[2]int]bool{}
	for _, s := range songs {
		n := [2]int{max(s.disc, 1), s.track}
		if s.track > 0 && seen[n] {
			return by(func(s song) string { return mainArtist(s.tags.Artist) })
		}
		seen[n] = true
	}
	return [][]song{songs}
}

// albumArtist is the stated album artist, else the artist of most songs,
// else "Various Artists" ("" when no song names one).
func albumArtist(songs []song) string {
	count, names, named := map[string]int{}, map[string]string{}, 0
	compilation := false
	for _, s := range songs {
		if s.tags.AlbumArtist != "" {
			return s.tags.AlbumArtist
		}
		compilation = compilation || s.tags.Compilation
		if s.tags.Artist != "" {
			a := mainArtist(s.tags.Artist)
			k := store.MusicKey(a)
			count[k]++
			named++
			if names[k] == "" {
				names[k] = a
			}
		}
	}
	for k, n := range count {
		if n*2 > named {
			return names[k]
		}
	}
	if named > 0 || compilation {
		return variousArtists
	}
	return ""
}

func commonYear(songs []song) int {
	count := map[int]int{}
	for _, s := range songs {
		if s.tags.Year > 0 {
			count[s.tags.Year]++
		}
	}
	years := make([]int, 0, len(count))
	for y := range count {
		years = append(years, y)
	}
	sort.Slice(years, func(i, j int) bool {
		if count[years[i]] != count[years[j]] {
			return count[years[i]] > count[years[j]]
		}
		return years[i] < years[j]
	})
	if len(years) == 0 {
		return 0
	}
	return years[0]
}

func pick(names ...string) string {
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			return n
		}
	}
	return ""
}

// AlbumPath is an album's folder in the library: Music/Artist/Album (Year).
func AlbumPath(artist, title string, year int) string {
	folder := component(title)
	if year > 0 {
		folder = fmt.Sprintf("%s (%d)", folder, year)
	}
	return path.Join(Folder, component(artist), folder)
}

// TrackName is a track's file name: "01 - Title.flac", or "1-01 - Title.flac"
// on albums with several discs.
func TrackName(disc, track int, multiDisc bool, title, ext string) string {
	name := component(title)
	if track > 0 {
		name = fmt.Sprintf("%02d - %s", track, name)
		if multiDisc {
			name = fmt.Sprintf("%d-%s", max(disc, 1), name)
		}
	}
	return name + strings.ToLower(ext)
}

// component makes a file or folder name that is safe everywhere and isn't
// hidden ("...And Justice for All").
func component(s string) string {
	if n := strings.TrimLeft(importer.SafeName(s), ". "); n != "" {
		return n
	}
	return "Unknown"
}
