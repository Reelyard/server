package api

// Alternatives: other releases to use instead of a download that stopped
// for lack of peers. The tracker replaces those of tracked titles by itself;
// this is for downloads started by hand.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/reelyard/server/internal/engine"
	"github.com/reelyard/server/internal/profile"
	"github.com/reelyard/server/internal/release"
	"github.com/reelyard/server/internal/search"
	"github.com/reelyard/server/internal/store"
)

const (
	altCacheFor = 10 * time.Minute
	altMax      = 3 // suggestions per download
	altSearches = 2 // supplier searches at once: the page asks for every stopped download
	// altHealthy is how many seeders make a release a safe bet. Below it,
	// a better-seeded release wins over one of the same quality.
	altHealthy = 5
)

type altEntry struct {
	at  time.Time
	res *search.Result
}

// altCache keeps supplier answers for a while, so opening the page again
// doesn't repeat the searches.
type altCache struct {
	mu    sync.Mutex
	m     map[string]altEntry
	slots chan struct{}
}

func newAltCache() *altCache {
	return &altCache{m: map[string]altEntry{}, slots: make(chan struct{}, altSearches)}
}

func (c *altCache) get(k string) (*search.Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || time.Since(e.at) > altCacheFor {
		return nil, false
	}
	return e.res, true
}

func (c *altCache) put(k string, res *search.Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) > 200 {
		c.m = map[string]altEntry{}
	}
	c.m[k] = altEntry{time.Now(), res}
}

// altSearch asks the suppliers for a title's streams, or the cache.
func (s *Server) altSearch(ctx context.Context, typ, id string) (*search.Result, error) {
	key := typ + "|" + id
	if res, ok := s.alts.get(key); ok {
		return res, nil
	}
	select {
	case s.alts.slots <- struct{}{}:
		defer func() { <-s.alts.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if res, ok := s.alts.get(key); ok { // found while waiting for a slot
		return res, nil
	}
	res, err := s.Search.Streams(ctx, typ, id)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Don't hold on to an answer a supplier is missing from.
	if !slices.ContainsFunc(res.Suppliers, func(r search.SupplierResult) bool { return r.Error != "" }) {
		s.alts.put(key, res)
	}
	return res, nil
}

// alternatives returns the best-fitting seeded releases to use instead of
// d, best first; none when d didn't stop for lack of peers, isn't linked to
// a title, or belongs to the tracker (which replaces it by itself).
func (s *Server) alternatives(ctx context.Context, d *engine.Status) ([]search.Candidate, error) {
	out := []search.Candidate{}
	if !d.Starved || s.Search == nil {
		return out, nil
	}
	_, season, episode, err := search.ParseID(d.TitleType, d.TitleID)
	if err != nil {
		return out, nil
	}
	var prof *store.Profile
	it, err := s.Store.ItemByItemID(ctx, d.TitleID)
	switch {
	case errors.Is(err, store.ErrNotFound): // not tracked
	case err != nil:
		return nil, err
	case it.State == store.ItemDownloading && it.DownloadID != nil && *it.DownloadID == d.ID:
		return out, nil
	default:
		ti, err := s.Store.GetTitle(ctx, it.TitleID)
		if err != nil {
			return nil, err
		}
		if prof, err = s.Store.GetProfile(ctx, ti.ProfileID); err != nil {
			return nil, err
		}
	}
	blocked, err := s.Store.BlockedFor(ctx, d.TitleID)
	if err != nil {
		return nil, err
	}
	res, err := s.altSearch(ctx, d.TitleType, d.TitleID)
	if err != nil {
		return nil, err
	}

	var cands []search.Candidate
	if prof != nil {
		cx := profile.Context{Episode: d.TitleType == "series", Season: season, Number: episode, Blocked: blocked}
		for _, r := range profile.Rank(prof, res.Candidates, cx) {
			if r.Eval.Accepted {
				cands = append(cands, r.Candidate)
			}
		}
	} else {
		cands = likeFirst(res.Candidates, d)
	}
	for _, c := range cands {
		if len(out) == altMax {
			break
		}
		// Only releases known to have seeders: that's the point.
		if !c.Usable || len(c.Problems) > 0 || c.Stream.Seeders <= 0 ||
			strings.EqualFold(c.InfoHash, d.InfoHash) || blocked[strings.ToLower(c.InfoHash)] {
			continue
		}
		idx := -1
		if c.FileIdx != nil {
			idx = *c.FileIdx
		}
		if _, have := s.Engine.Find(c.InfoHash, idx); have {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// likeFirst orders candidates for a download with no quality profile: well
// seeded first, then in the same language and resolution as d, then by
// seeders.
func likeFirst(in []search.Candidate, d *engine.Status) []search.Candidate {
	was := release.Parse(d.Name)
	for _, c := range in {
		if strings.EqualFold(c.InfoHash, d.InfoHash) { // still listed: the addon knows more than the name
			was = c.Stream.Info
			break
		}
	}
	rank := func(c search.Candidate) int {
		n := 0
		if c.Stream.Seeders >= altHealthy {
			n += 4
		}
		if sameLanguage(was.Languages, c.Stream.Info.Languages) {
			n += 2
		}
		if was.Resolution != "" && c.Stream.Info.Resolution == was.Resolution {
			n++
		}
		return n
	}
	out := slices.Clone(in)
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := rank(out[i]), rank(out[j]); a != b {
			return a > b
		}
		return out[i].Stream.Seeders > out[j].Stream.Seeders
	})
	return out
}

// sameLanguage reports whether two releases share an audio language.
// Untagged counts as English, as in profiles.
func sameLanguage(a, b []string) bool {
	en := []string{"en"}
	if len(a) == 0 {
		a = en
	}
	if len(b) == 0 {
		b = en
	}
	return slices.ContainsFunc(a, func(l string) bool { return slices.Contains(b, l) })
}

func (s *Server) listAlternatives(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := s.Engine.Get(id)
	if err != nil {
		s.downloadErr(w, "get download", err)
		return
	}
	alts, err := s.alternatives(r.Context(), d)
	if err != nil {
		if r.Context().Err() == nil {
			s.internal(w, "find alternatives", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alternatives": alts})
}

// replaceDownload starts one of a stopped download's alternatives and
// removes the stopped one with its partial data.
func (s *Server) replaceDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Key string `json:"key"` // the alternative's key
	}
	if !decode(w, r, &body) {
		return
	}
	d, err := s.Engine.Get(id)
	if err != nil {
		s.downloadErr(w, "get download", err)
		return
	}
	alts, err := s.alternatives(r.Context(), d)
	if err != nil {
		s.internal(w, "find alternatives", err)
		return
	}
	i := slices.IndexFunc(alts, func(c search.Candidate) bool { return c.Key == body.Key })
	if i < 0 {
		writeError(w, http.StatusConflict, "This release can't replace the download any more. Reload the page for new suggestions.")
		return
	}
	c := alts[i]
	st, err := s.Engine.Add(r.Context(), engine.AddRequest{
		InfoHash: c.InfoHash, FileIdx: c.FileIdx, Sources: c.Sources, Name: c.Stream.TorrentName,
		TitleType: d.TitleType, TitleID: d.TitleID, TitleName: d.TitleName, Seeders: &c.Stream.Seeders,
	})
	if err != nil {
		s.downloadErr(w, "add replacement", err)
		return
	}
	// So it isn't suggested again if the new one stops too.
	if err := s.Store.Block(r.Context(), store.BlockedRelease{InfoHash: d.InfoHash, FileIdx: d.FileIdx, ItemID: d.TitleID, Name: d.Name, Reason: "no peers; replaced by hand"}); err != nil {
		s.Log.Warn("block replaced release", "id", id, "err", err)
	}
	if err := s.Engine.Remove(r.Context(), id, true); err != nil && !errors.Is(err, engine.ErrNotFound) {
		s.internal(w, "remove replaced download", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"download": st})
}
