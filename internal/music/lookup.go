package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/store"
)

// lookupAgain is how long to wait before asking about an album again.
const lookupAgain = 30 * 24 * time.Hour

const maxCover = 15 << 20

var errNoCover = errors.New("no cover")

// runLookups fills in missing covers and years whenever the library changed.
func (s *Service) runLookups(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.lookup:
		}
		if err := s.lookUpMissing(ctx); err != nil && ctx.Err() == nil {
			s.o.Log.Info("music: MusicBrainz isn't answering; trying again after the next scan", "err", err)
		}
	}
}

func (s *Service) lookUpMissing(ctx context.Context) error {
	if !LoadSettings(ctx, s.o.Store).Lookup {
		return nil
	}
	albums, err := s.o.Store.MusicAlbumsToLookUp(ctx, time.Now().Add(-lookupAgain))
	if err != nil {
		return err
	}
	for _, a := range albums {
		if !LoadSettings(ctx, s.o.Store).Lookup {
			return nil
		}
		if err := s.lookUp(ctx, a); err != nil {
			return err
		}
	}
	return nil
}

// lookUp asks MusicBrainz about one album. An error means a service didn't
// answer, not that it doesn't know the album.
func (s *Service) lookUp(ctx context.Context, a store.MusicAlbum) error {
	id, year, err := s.releaseGroup(ctx, a)
	if err != nil {
		return err
	}
	if id != "" && a.Cover == "" {
		cover, err := s.fetchCover(ctx, a, id)
		if err != nil && !errors.Is(err, errNoCover) {
			return err
		}
		if cover != "" {
			if err := s.o.Store.SetMusicCover(ctx, a.ID, cover); err != nil {
				return err
			}
		}
	}
	if err := s.o.Store.SetMusicLookup(ctx, a.ID, id, year); err != nil {
		return err
	}
	if id != "" {
		s.changed()
	}
	return nil
}

type releaseGroup struct {
	ID     string `json:"id"`
	Score  int    `json:"score"`
	Title  string `json:"title"`
	First  string `json:"first-release-date"`
	Artist []struct {
		Name   string `json:"name"`
		Join   string `json:"joinphrase"`
		Artist struct {
			Name string `json:"name"`
		} `json:"artist"`
	} `json:"artist-credit"`
}

// releaseGroup finds an album's MusicBrainz id and the year it first came
// out ("" when MusicBrainz doesn't have it, or it isn't clearly the same).
func (s *Service) releaseGroup(ctx context.Context, a store.MusicAlbum) (string, int, error) {
	if a.MBReleaseGroup != "" {
		var g releaseGroup
		err := s.mb(ctx, "/release-group/"+a.MBReleaseGroup+"?fmt=json", &g)
		var he httpStatus
		if errors.As(err, &he) && he == http.StatusNotFound {
			return "", 0, nil
		}
		return a.MBReleaseGroup, importer.YearFrom(g.First), err
	}
	title := edition.ReplaceAllString(a.Title, "")
	q := fmt.Sprintf(`releasegroup:"%s"`, phrase(title))
	if a.Artist != variousArtists {
		q += fmt.Sprintf(` AND artist:"%s"`, phrase(a.Artist))
	}
	var body struct {
		Groups []releaseGroup `json:"release-groups"`
	}
	if err := s.mb(ctx, "/release-group?fmt=json&limit=10&query="+url.QueryEscape(q), &body); err != nil {
		return "", 0, err
	}
	for _, g := range body.Groups {
		if g.Score >= 90 && sameName(g.Title, title) && g.by(a.Artist) {
			return g.ID, importer.YearFrom(g.First), nil
		}
	}
	return "", 0, nil
}

func (g *releaseGroup) by(artist string) bool {
	full := ""
	for _, c := range g.Artist {
		if sameName(c.Name, artist) || sameName(c.Artist.Name, artist) {
			return true
		}
		full += c.Name + c.Join
	}
	return sameName(full, artist)
}

// edition is what stores add to an album's title.
var edition = regexp.MustCompile(`(?i)\s*[(\[][^)\]]*\b(?:deluxe|edition|remaster(?:ed)?|expanded|anniversary|bonus|version|explicit|mono|stereo)\b[^)\]]*[)\]]`)

// phrase escapes s for a quoted part of a MusicBrainz query.
func phrase(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }

// sameName compares names by their letters and digits only.
func sameName(a, b string) bool {
	norm := func(s string) string {
		s = strings.ReplaceAll(strings.ToLower(s), "&", "and")
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, s)
	}
	x, y := norm(a), norm(b)
	if x == "" || y == "" { // names made of symbols only
		return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	return x == y
}

type httpStatus int

func (e httpStatus) Error() string { return fmt.Sprintf("answered HTTP %d", int(e)) }

func (s *Service) mb(ctx context.Context, p string, dst any) error {
	if err := s.limit.Wait(ctx); err != nil {
		return err
	}
	b, err := s.get(ctx, s.mbBase+p, 4<<20)
	if err != nil {
		return fmt.Errorf("musicbrainz: %w", err)
	}
	return json.Unmarshal(b, dst)
}

func (s *Service) get(ctx context.Context, u string, limit int64) ([]byte, error) {
	return s.getAs(ctx, s.o.UserAgent, u, limit)
}

func (s *Service) getAs(ctx context.Context, agent, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", agent)
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpStatus(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("the answer is over %d MB", limit>>20)
	}
	return b, err
}

// fetchCover saves an album's front cover from the Cover Art Archive in its
// folder, unless other albums share that folder.
func (s *Service) fetchCover(ctx context.Context, a store.MusicAlbum, id string) (string, error) {
	albums, err := s.o.Store.ListMusicAlbums(ctx)
	if err != nil {
		return "", err
	}
	for _, o := range albums {
		if o.ID != a.ID && o.Dir == a.Dir {
			return "", errNoCover
		}
	}
	b, err := s.get(ctx, s.caaBase+"/release-group/"+id+"/front-1200", maxCover)
	var he httpStatus
	if errors.As(err, &he) && he < 500 && he != http.StatusTooManyRequests {
		return "", errNoCover
	}
	if err != nil {
		return "", fmt.Errorf("cover art archive: %w", err)
	}
	ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png"}[http.DetectContentType(b)]
	if ext == "" {
		return "", errNoCover
	}
	name, err := saveCover(b, ext, filepath.Join(s.o.LibraryDir, filepath.FromSlash(a.Dir)))
	if err != nil {
		// A folder that can't be written to, or was moved meanwhile.
		s.o.Log.Debug("music: save cover", "album", a.Title, "err", err)
		return "", errNoCover
	}
	return path.Join(a.Dir, name), nil
}
