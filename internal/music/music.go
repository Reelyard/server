// Package music keeps the music library: it files new music into
// Music/Artist/Album (Year), keeps an index of that folder, and fills in
// missing covers and years from MusicBrainz.
//
// The files are the truth. Whatever is in the Music folder is in the library,
// whether Reelyard put it there or not; the database only indexes it.
package music

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/reelyard/server/internal/events"
	"github.com/reelyard/server/internal/store"
)

const (
	pollEvery = 15 * time.Second // looking for new files in the import folder
	scanEvery = time.Hour        // looking for changes in the Music folder
)

// Options configures a Service.
type Options struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	// LibraryDir holds the Music folder.
	LibraryDir string
	// ImportDir is where people drop new music.
	ImportDir string
	// CacheDir keeps songs converted for browsers.
	CacheDir  string
	UserAgent string
	// OnImported runs after new music is in the library.
	OnImported func()
}

// Service runs the music library.
type Service struct {
	o       Options
	ffprobe string
	ffmpeg  string
	http    *http.Client
	mbBase  string
	caaBase string
	limit   *rate.Limiter // MusicBrainz allows one request a second

	work   sync.Mutex // held while files are moved or indexed
	wake   chan struct{}
	lookup chan struct{}

	mu       sync.Mutex
	busy     string
	problems []Problem
	waiting  int
	rescan   bool
	ready    map[string]Names  // import folders to take now, with names the user gave
	seen     map[string]string // import folder → its state at the last look
	failed   map[string]failure

	archiveBase string
	fetchHTTP   *http.Client // no overall time limit: albums are big
	fetchWake   chan struct{}
	fetches     []*Fetch // guarded by mu
	stopFetch   context.CancelFunc
	retryWait   time.Duration

	convMu       sync.Mutex
	converting   map[string]*conversion // by file name
	convSlots    chan struct{}
	maxConverted int64
}

// Problem is music in the import folder that couldn't be filed.
type Problem struct {
	// Folder is relative to the import folder; "" is the folder itself.
	Folder string `json:"folder"`
	Files  int    `json:"files"`
	Reason string `json:"reason"`
	// NeedsNames is set when giving the artist and album would solve it.
	NeedsNames bool `json:"needsNames,omitempty"`
	// Guess is what the folder's name suggests.
	Guess Names `json:"guess"`
}

type failure struct {
	state    string // the folder's state when it failed: tried again once it changes
	problems []Problem
}

// Status is what the music library is doing.
type Status struct {
	ImportDir string `json:"importDir"`
	MusicDir  string `json:"musicDir"`
	// Tools is false when ffprobe is missing: music can't be read without it.
	Tools bool `json:"tools"`
	// Busy is "", "scanning" or "importing".
	Busy string `json:"busy"`
	// Waiting counts import folders still being copied to.
	Waiting  int       `json:"waiting"`
	Problems []Problem `json:"problems"`
	Settings Settings  `json:"settings"`
	// Fetches are the albums coming from the Internet Archive.
	Fetches []Fetch `json:"fetches"`
}

// Settings are the user's choices.
type Settings struct {
	// Lookup asks MusicBrainz and the Cover Art Archive for missing covers
	// and years.
	Lookup bool `json:"lookup"`
}

const settingsKey = "music"

// LoadSettings returns the saved settings, or the defaults.
func LoadSettings(ctx context.Context, st *store.Store) Settings {
	s := Settings{Lookup: true}
	_ = st.GetSetting(ctx, settingsKey, &s)
	return s
}

// New returns a Service. Call Run to start it.
func New(o Options) *Service {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Service{
		o: o, http: &http.Client{Timeout: 30 * time.Second},
		mbBase: "https://musicbrainz.org/ws/2", caaBase: "https://coverartarchive.org",
		limit: rate.NewLimiter(rate.Every(1100*time.Millisecond), 1),
		wake:  make(chan struct{}, 1), lookup: make(chan struct{}, 1),
		archiveBase: "https://archive.org", fetchHTTP: &http.Client{}, fetchWake: make(chan struct{}, 1), retryWait: 5 * time.Second,
		ready: map[string]Names{}, seen: map[string]string{}, failed: map[string]failure{}, rescan: true,
		converting: map[string]*conversion{}, convSlots: make(chan struct{}, convertAtOnce), maxConverted: maxConverted,
	}
	s.ffprobe, _ = exec.LookPath("ffprobe")
	s.ffmpeg, _ = exec.LookPath("ffmpeg")
	return s
}

// within reports whether dir is top or inside it.
func within(dir, top string) bool {
	rel, err := filepath.Rel(top, dir)
	return err == nil && filepath.IsLocal(rel)
}

func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Run imports and indexes music until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if err := os.MkdirAll(s.o.ImportDir, 0o755); err != nil {
		s.o.Log.Warn("music: can't create the import folder", "dir", s.o.ImportDir, "err", err)
	}
	if music := filepath.Join(s.o.LibraryDir, Folder); within(s.o.ImportDir, music) || within(music, s.o.ImportDir) {
		s.o.Log.Error("music: the import folder and the library's Music folder overlap, so the music library is off", "import", s.o.ImportDir, "music", music)
		return
	}
	if s.ffprobe == "" {
		s.o.Log.Info("music: ffprobe isn't installed, so the music library is off")
		return
	}
	go s.runLookups(ctx)
	fetching := make(chan struct{})
	go func() {
		defer close(fetching)
		s.runFetches(ctx)
	}()
	defer func() { <-fetching }()
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	last := time.Now()
	for {
		if time.Since(last) >= scanEvery {
			s.setRescan()
		}
		if s.takeRescan() {
			last = time.Now()
			if err := s.Scan(ctx); err != nil && ctx.Err() == nil {
				s.o.Log.Warn("music: scan", "err", err)
			}
		}
		if err := s.importPass(ctx); err != nil && ctx.Err() == nil {
			s.o.Log.Warn("music: import", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
	}
}

func (s *Service) setRescan() {
	s.mu.Lock()
	s.rescan = true
	s.mu.Unlock()
}

func (s *Service) takeRescan() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rescan
	s.rescan = false
	return r
}

// Rescan asks for the Music folder to be read again, soon.
func (s *Service) Rescan() {
	s.setRescan()
	poke(s.wake)
}

// Status reports what the library is doing.
func (s *Service) Status(ctx context.Context) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{
		ImportDir: s.o.ImportDir, MusicDir: filepath.Join(s.o.LibraryDir, Folder), Tools: s.ffprobe != "",
		Busy: s.busy, Waiting: s.waiting, Problems: append([]Problem{}, s.problems...), Settings: LoadSettings(ctx, s.o.Store),
		Fetches: s.fetchList(),
	}
}

// SaveSettings stores the user's choices.
func (s *Service) SaveSettings(ctx context.Context, set Settings) error {
	if err := s.o.Store.SetSetting(ctx, settingsKey, set); err != nil {
		return err
	}
	if set.Lookup {
		poke(s.lookup)
	}
	return nil
}

func (s *Service) setBusy(what string) {
	s.mu.Lock()
	changed := s.busy != what
	s.busy = what
	s.mu.Unlock()
	if changed {
		s.changed()
	}
}

// changed tells open pages to ask for the library again.
func (s *Service) changed() {
	if s.o.Bus != nil {
		s.o.Bus.Publish(events.Event{Type: "music", Data: struct{}{}})
	}
}

func (s *Service) activity(ctx context.Context, level, msg string) {
	a, err := s.o.Store.AddActivity(ctx, level, "music", "", msg)
	if err == nil && s.o.Bus != nil {
		s.o.Bus.Publish(events.Event{Type: "activity", Data: a})
	}
}

// walk lists the regular files under root/sub, leaving out hidden ones.
// complete is false when some folder couldn't be read.
func walk(ctx context.Context, root, sub string) (files []file, complete bool, err error) {
	complete = true
	start := filepath.Join(root, filepath.FromSlash(sub))
	err = filepath.WalkDir(start, func(p string, d fs.DirEntry, werr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if werr != nil {
			if p == start {
				return werr
			}
			complete = false
			return nil
		}
		if p != start && hidden(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			complete = false
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, file{rel: filepath.ToSlash(rel), abs: p, size: fi.Size(), mtime: fi.ModTime().UnixNano()})
		return nil
	})
	return files, complete, err
}

// hidden reports names that aren't the user's files: dot files, and the
// folders NAS systems keep their own data in.
func hidden(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") || name == "#recycle" || name == "$RECYCLE.BIN"
}

// probe reads the tags of files, a few at a time. Unreadable ones have none.
func (s *Service) probe(ctx context.Context, files []file) []song {
	out := make([]song, len(files))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, f := range files {
		out[i].file = f
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			t, err := probeTags(ctx, s.ffprobe, f.abs)
			if err != nil {
				s.o.Log.Debug("music: can't read file", "file", f.rel, "err", err)
				return
			}
			out[i].tags = t
		}()
	}
	wg.Wait()
	return out
}
