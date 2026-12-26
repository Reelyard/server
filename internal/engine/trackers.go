package engine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Trackers introduce peers to each other. Besides a torrent's own and
// DefaultTrackers, public torrents use some from a list that others keep up
// to date (Options.TrackerLists), fetched once a day.

// TrackerLists are the addresses of the tracker list, tried in order.
var TrackerLists = []string{
	"https://raw.githubusercontent.com/XIU2/TrackersListCollection/master/best.txt",
	"https://cdn.jsdelivr.net/gh/XIU2/TrackersListCollection/best.txt",
}

const (
	trackerListKey = "tracker_list"
	// maxTrackers is how many trackers the list may bring a torrent to.
	// Each one learns this address and what it's downloading, so not all.
	maxTrackers      = 20
	minListed        = 5 // fewer than this isn't a list worth replacing the old one with
	maxListed        = 500
	maxListBytes     = 1 << 20
	listEvery        = 24 * time.Hour
	listRetry        = time.Hour
	listFirst        = 10 * time.Second
	listFetchTimeout = 30 * time.Second
)

// trackerList is the last good copy of the list, as saved.
type trackerList struct {
	Trackers  []string  `json:"trackers"`
	FetchedAt time.Time `json:"fetchedAt"`
}

// TrackerListStatus says how fresh the list is.
type TrackerListStatus struct {
	Count     int        `json:"count"`
	FetchedAt *time.Time `json:"fetchedAt"`
	Error     string     `json:"error,omitempty"` // why the last update failed
}

// TrackerList reports on the public tracker list.
func (e *Engine) TrackerList() TrackerListStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := TrackerListStatus{Count: len(e.list.Trackers), Error: e.listErr}
	if !e.list.FetchedAt.IsZero() {
		t := e.list.FetchedAt
		s.FetchedAt = &t
	}
	return s
}

// trackersFor lists the trackers a torrent uses: its own, and for public
// torrents the built-in ones and then some of the list, up to maxTrackers.
// Caller holds e.mu.
func (e *Engine) trackersFor(infoHash string, own []string, private bool) []string {
	var out []string
	seen := map[string]bool{}
	add := func(u string) {
		if k := strings.ToLower(u); !seen[k] {
			seen[k] = true
			out = append(out, u)
		}
	}
	for _, u := range own {
		add(u)
	}
	if private || e.opts.NoDefaultTrackers {
		return out
	}
	for _, u := range DefaultTrackers {
		add(u)
	}
	if e.settings.TrackerListOff {
		return out
	}
	for _, u := range pickOrder(infoHash, e.list.Trackers) {
		if len(out) >= maxTrackers {
			break
		}
		add(u)
	}
	return out
}

// pickOrder orders the list differently for each torrent but always the
// same for one torrent, so restarts don't tell yet more trackers about it.
func pickOrder(infoHash string, list []string) []string {
	type ranked struct {
		url  string
		rank [sha1.Size]byte
	}
	rs := make([]ranked, len(list))
	for i, u := range list {
		rs[i] = ranked{u, sha1.Sum([]byte(infoHash + " " + u))}
	}
	slices.SortFunc(rs, func(a, b ranked) int {
		return cmp.Or(bytes.Compare(a.rank[:], b.rank[:]), strings.Compare(a.url, b.url))
	})
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.url
	}
	return out
}

// parseTrackerList reads one tracker address per line and keeps the UDP
// ones on public addresses.
func parseTrackerList(b []byte) []string {
	var out []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() && len(out) < maxListed {
		u, err := url.Parse(strings.ToLower(strings.TrimSpace(sc.Text())))
		if err != nil || u.Scheme != "udp" || u.User != nil || !publicHost(u.Hostname()) {
			continue
		}
		if p, err := strconv.Atoi(u.Port()); err != nil || p < 1 || p > 65535 {
			continue
		}
		s := "udp://" + u.Host + "/announce"
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func publicHost(h string) bool {
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.IsGlobalUnicast() && !ip.IsPrivate()
	}
	return strings.Contains(h, ".") && !strings.HasSuffix(h, ".local") && !strings.HasSuffix(h, ".localhost")
}

// runTrackerList keeps the list fresh until ctx ends.
func (e *Engine) runTrackerList(ctx context.Context) {
	defer close(e.listDone)
	t := time.NewTimer(listFirst)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.listWake: // the setting changed
		case <-t.C:
		}
		t.Reset(e.updateTrackerList(ctx))
	}
}

// updateTrackerList fetches the list if it's due, and returns when to look
// again. If no address works, the last good copy stays in use.
func (e *Engine) updateTrackerList(ctx context.Context) time.Duration {
	e.mu.Lock()
	off, at := e.settings.TrackerListOff, e.list.FetchedAt
	e.mu.Unlock()
	if off {
		return listEvery
	}
	// A time in the future (the clock was wrong) counts as due.
	if age := e.opts.Now().Sub(at); age >= 0 && age < listEvery {
		return listEvery - age
	}
	var trackers []string
	var err error
	for _, u := range e.opts.TrackerLists {
		if trackers, err = e.fetchTrackerList(ctx, u); err == nil {
			break
		}
		e.opts.Log.Debug("fetch tracker list", "url", u, "err", err)
	}
	if ctx.Err() != nil {
		return listRetry
	}
	if err != nil {
		e.opts.Log.Warn("couldn't update the tracker list", "err", err)
		e.mu.Lock()
		e.listErr = err.Error()
		e.mu.Unlock()
		return listRetry
	}
	l := trackerList{Trackers: trackers, FetchedAt: e.opts.Now().UTC()}
	if err := e.opts.Store.SetSetting(ctx, trackerListKey, l); err != nil {
		e.opts.Log.Warn("save tracker list", "err", err)
	}
	e.mu.Lock()
	e.list, e.listErr = l, ""
	e.mu.Unlock()
	e.opts.Log.Info("tracker list updated", "trackers", len(trackers))
	return listEvery
}

func (e *Engine) fetchTrackerList(ctx context.Context, from string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, listFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Reelyard")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered HTTP %d", req.URL.Host, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxListBytes))
	if err != nil {
		return nil, err
	}
	l := parseTrackerList(b)
	if len(l) < minListed {
		return nil, errors.New("the answer from " + req.URL.Host + " isn't a tracker list")
	}
	return l, nil
}
