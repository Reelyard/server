package music

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/reelyard/server/internal/store"
)

// Scan brings the index in line with the Music folder.
func (s *Service) Scan(ctx context.Context) error {
	s.work.Lock()
	defer s.work.Unlock()
	s.setBusy("scanning")
	defer s.setBusy("")
	return s.index(ctx, "")
}

// index reads the Music folder, or only the album folder dir, into the
// database. Files that didn't change aren't opened. The caller holds s.work.
func (s *Service) index(ctx context.Context, dir string) error {
	sub := dir
	if sub == "" {
		sub = Folder
	}
	files, complete, err := walk(ctx, s.o.LibraryDir, sub)
	if errors.Is(err, fs.ErrNotExist) {
		// No Music folder. When the library is empty too, its disk is more
		// likely missing than everything deleted: keep the index.
		if rest, rerr := os.ReadDir(s.o.LibraryDir); rerr != nil || len(rest) == 0 {
			return nil
		}
	} else if err != nil {
		return err
	}

	all, err := s.o.Store.AllMusicTracks(ctx)
	if err != nil {
		return err
	}
	known := map[string]store.MusicTrack{}
	for _, t := range all {
		if dir == "" || strings.HasPrefix(t.Path, dir+"/") {
			known[t.Path] = t
		}
	}

	type group struct{ audio, images []file }
	groups := map[string]*group{}
	at := func(d string) *group {
		if groups[d] == nil {
			groups[d] = &group{}
		}
		return groups[d]
	}
	here := map[string]bool{}
	for _, f := range files {
		switch {
		case isAudio(f.rel):
			g := at(albumDir(f.rel))
			g.audio = append(g.audio, f)
			here[f.rel] = true
		case coverRank(f.rel) >= 0:
			g := at(path.Dir(f.rel))
			g.images = append(g.images, f)
		}
	}
	dirs := make([]string, 0, len(groups))
	for d, g := range groups {
		if len(g.audio) > 0 {
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	found := false
	for _, d := range dirs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		g := groups[d]
		changed := false
		albums := map[int64]bool{}
		for _, f := range g.audio {
			t, ok := known[f.rel]
			changed = changed || !ok || t.Size != f.size || t.MTime != f.mtime
			if ok {
				albums[t.AlbumID] = true
			}
		}
		cover := bestCover(g.images)
		if !changed {
			if err := s.refreshCover(ctx, albums, cover); err != nil {
				return err
			}
			continue
		}
		found = true
		if err := s.indexAlbum(ctx, d, g.audio, cover); err != nil {
			return err
		}
	}

	if complete {
		var gone []int64
		for p, t := range known {
			if !here[p] {
				gone = append(gone, t.ID)
			}
		}
		if found || len(gone) > 0 { // re-tagged files can leave an album empty
			if err := s.o.Store.DeleteMusicTracks(ctx, gone); err != nil {
				return err
			}
		}
		found = found || len(gone) > 0
	}
	if found {
		s.changed()
	}
	poke(s.lookup)
	return nil
}

// indexAlbum stores the albums in one folder.
func (s *Service) indexAlbum(ctx context.Context, dir string, files []file, cover string) error {
	songs := s.probe(ctx, files)
	if ctx.Err() != nil {
		return ctx.Err() // cut short: don't take the files for unreadable
	}
	guess := Names{}
	if parts := strings.Split(dir, "/"); len(parts) > 1 {
		guess = namesFromDir(strings.Join(parts[1:], "/"))
	}
	// Without an album in any tag, the folder's names are the ones the user
	// gave when adding it: they win over a stray artist tag.
	force := Names{}
	if guess.Artist != "" && !slices.ContainsFunc(songs, func(x song) bool { return x.tags != nil && x.tags.Album != "" }) {
		force = Names{Artist: guess.Artist, Album: guess.Album}
	}
	albums, unnamed := plan(songs, force, guess)
	for _, u := range unnamed {
		// It is in the library, so show it, under what is known.
		u.fill()
		artist := pick(u.tags.AlbumArtist, u.artist, "Unknown artist")
		u.artist = pick(u.artist, artist)
		title := pick(u.tags.Album, guess.Album, "Other songs")
		i := slices.IndexFunc(albums, func(a album) bool {
			return store.MusicKey(a.artist) == store.MusicKey(artist) && store.MusicKey(a.title) == store.MusicKey(title)
		})
		if i < 0 {
			albums, i = append(albums, album{artist: artist, title: title}), len(albums)
		}
		albums[i].songs = append(albums[i].songs, u)
	}
	for _, a := range albums {
		row := &store.MusicAlbum{Dir: dir, Artist: a.artist, Title: a.title, Year: a.year, MBReleaseGroup: a.releaseGroup}
		if len(albums) == 1 { // a folder with several albums has no cover of its own
			row.Cover = cover
			if cover == "" {
				row.Cover = s.embeddedCover(ctx, dir, a.songs)
			}
		}
		tracks := make([]store.MusicTrack, 0, len(a.songs))
		for _, x := range a.songs {
			tracks = append(tracks, store.MusicTrack{
				Path: x.rel, Title: x.title, Artist: x.artist, Disc: x.disc, Track: x.track, DurationSec: x.tags.DurationSec,
				Codec: x.tags.Codec, Bitrate: x.tags.Bitrate, SampleRate: x.tags.SampleRate, BitDepth: x.tags.BitDepth,
				Size: x.size, MTime: x.mtime,
			})
		}
		if _, err := s.o.Store.SaveMusicAlbum(ctx, row, tracks); err != nil {
			return err
		}
	}
	return nil
}

// embeddedCover saves the picture inside one of the songs next to them.
func (s *Service) embeddedCover(ctx context.Context, dir string, songs []song) string {
	for _, x := range songs {
		if x.tags.Picture == "" {
			continue
		}
		name, err := saveEmbedded(ctx, s.ffmpeg, x.abs, x.tags.Picture, filepath.Join(s.o.LibraryDir, filepath.FromSlash(dir)))
		if err != nil {
			s.o.Log.Debug("music: embedded cover", "file", x.rel, "err", err)
			return ""
		}
		return path.Join(dir, name)
	}
	return ""
}

// refreshCover notices a cover added to or removed from an album's folder.
func (s *Service) refreshCover(ctx context.Context, albums map[int64]bool, cover string) error {
	if len(albums) != 1 {
		return nil
	}
	for id := range albums {
		a, err := s.o.Store.GetMusicAlbum(ctx, id)
		if err != nil || a.Cover == cover {
			return err
		}
		if err := s.o.Store.SetMusicCover(ctx, id, cover); err != nil {
			return err
		}
		s.changed()
	}
	return nil
}

// coverRank is how likely a picture is the front cover by its name: 0 is
// best, -1 means it isn't one.
func coverRank(rel string) int {
	name := strings.ToLower(path.Base(rel))
	ext := path.Ext(name)
	if ext != ".jpg" && ext != ".jpeg" && ext != ".png" && ext != ".webp" {
		return -1
	}
	return slices.Index([]string{"cover", "folder", "front", "album", "albumart"}, strings.TrimSuffix(name, ext))
}

func bestCover(images []file) string {
	best, rank := "", -1
	for _, f := range images {
		if r := coverRank(f.rel); r >= 0 && (rank < 0 || r < rank) {
			best, rank = f.rel, r
		}
	}
	return best
}
