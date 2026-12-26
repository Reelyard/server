// Package app wires Reelyard's parts together and runs them.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/reelyard/server/internal/api"
	"github.com/reelyard/server/internal/auth"
	"github.com/reelyard/server/internal/config"
	"github.com/reelyard/server/internal/discovery"
	"github.com/reelyard/server/internal/dlna"
	"github.com/reelyard/server/internal/engine"
	"github.com/reelyard/server/internal/events"
	"github.com/reelyard/server/internal/importer"
	"github.com/reelyard/server/internal/mediaserver"
	"github.com/reelyard/server/internal/metadata"
	"github.com/reelyard/server/internal/music"
	"github.com/reelyard/server/internal/profile"
	"github.com/reelyard/server/internal/search"
	"github.com/reelyard/server/internal/store"
	"github.com/reelyard/server/internal/stremio"
	"github.com/reelyard/server/internal/suppliers"
	"github.com/reelyard/server/internal/tracker"
	"github.com/reelyard/server/internal/update"
	"github.com/reelyard/server/internal/version"
)

// App is a running Reelyard instance.
type App struct {
	Config *config.Config
	Log    *slog.Logger
	UI     fs.FS
	// OnRebind runs when the bound network interface changes address
	// (set by the service runner to restart Reelyard).
	OnRebind func()
	// Restart, when set, stops Reelyard so the service manager starts it
	// again (used after the folders change).
	Restart func()

	store  *store.Store
	engine *engine.Engine
	dlna   *dlna.Server
	mdns   *discovery.Responder
	http   *http.Server
	cancel context.CancelFunc
	done   chan struct{}
	// musicDone closes once no music is being moved any more.
	musicDone chan struct{}
	addr      net.Addr
}

// Start opens the database and starts serving. It returns once the
// listener is bound, so callers can report the address.
func (a *App) Start(ctx context.Context) error {
	if a.Log == nil {
		a.Log = slog.Default()
	}
	if err := a.Config.EnsureDirs(); err != nil {
		return err
	}
	st, err := store.Open(ctx, a.Config.DBPath())
	if err != nil {
		return err
	}
	a.store = st

	bus := events.New()
	eng, err := engine.New(ctx, engine.Options{
		Store: st, Bus: bus, Log: a.Log,
		DataDir: a.Config.DataDir, DownloadDir: a.Config.DownloadDir, ListenPort: a.Config.TorrentPort,
		BindInterface: a.Config.BindInterface, OnRebind: a.OnRebind,
		TrackerLists: engine.TrackerLists,
	})
	if err != nil {
		st.Close()
		return err
	}
	a.engine = eng

	client := stremio.New("Reelyard/" + version.Version)
	sup := &suppliers.Service{Store: st, Client: client}
	meta := metadata.New(client)
	srch := &search.Service{Suppliers: sup, Client: client}
	if err := profile.EnsureDefaults(ctx, st); err != nil {
		eng.Close()
		st.Close()
		return fmt.Errorf("create default profiles: %w", err)
	}
	trk := tracker.New(tracker.Options{Store: st, Meta: meta, Search: srch, Downloads: eng, Bus: bus, Log: a.Log})
	eng.SetLimitsFor(trk.Limits)
	media := mediaserver.New(ctx, mediaserver.Options{Store: st, Log: a.Log})
	readers := &importer.Readers{}
	mus := music.New(music.Options{
		Store: st, Bus: bus, Log: a.Log, LibraryDir: a.Config.LibraryDir, ImportDir: a.Config.MusicImport(),
		CacheDir: filepath.Join(a.Config.DataDir, "music-cache"),
		// MusicBrainz asks apps to say where their makers can be reached.
		UserAgent:  "Reelyard/" + version.Version + " ( https://github.com/reelyard/server )",
		OnImported: media.Kick,
	})
	imp := importer.New(importer.Options{
		Store: st, Downloads: eng, Meta: meta, Suppliers: sup, Client: client, Bus: bus, Log: a.Log,
		LibraryDir: a.Config.LibraryDir, DownloadDir: a.Config.DownloadDir,
		SubtitleLangsFor: trk.SubtitleLangs, CheckAudio: trk.CheckAudio, AudioLangsFor: trk.AudioLangs, AfterImport: trk.Kick,
		OnImported: media.Kick, Readers: readers,
		Music: mus.AddDownload,
	})
	a.dlna = dlna.New(ctx, dlna.Options{
		Reading: readers.Start,
		Store:   st, LibraryDir: a.Config.LibraryDir, Log: a.Log, ExcludeInterface: a.Config.BindInterface,
		SubtitleLangs: func() []string { return importer.LoadSettings(context.Background(), st).SubtitleLangs },
	})
	eng.OnComplete(imp.Enqueue)
	upd := update.New(update.Options{Store: st, Log: a.Log, Current: version.Version, Restart: a.Restart})
	srv := &api.Server{
		Store: st, Auth: auth.New(st), Config: a.Config, UI: a.UI, Log: a.Log,
		Suppliers:    sup,
		Meta:         meta,
		Importer:     imp,
		Music:        mus,
		Tracker:      trk,
		Search:       srch,
		Engine:       eng,
		Bus:          bus,
		DLNA:         a.dlna,
		MediaServers: media,
		Readers:      readers,
		Restart:      a.Restart,
		Updates:      upd,
	}
	a.http = &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	a.http.RegisterOnShutdown(srv.Shutdown)
	ln, err := net.Listen("tcp", a.Config.Listen)
	if err != nil {
		eng.Close()
		st.Close()
		return fmt.Errorf("listen on %s: %w", a.Config.Listen, err)
	}
	a.addr = ln.Addr()

	runCtx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.done = make(chan struct{})
	a.musicDone = make(chan struct{})
	go func() {
		defer close(a.done)
		if err := a.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.Log.Error("http server stopped", "err", err)
		}
	}()
	a.dlna.Start()
	a.announce(srv)
	go a.housekeeping(runCtx)
	go imp.Run(runCtx)
	go trk.Run(runCtx)
	go func() {
		defer close(a.musicDone)
		mus.Run(runCtx)
	}()
	go upd.Run(runCtx)

	a.Log.Info("reelyard started", "version", version.Version, "listen", a.addr.String(),
		"data", a.Config.DataDir, "downloads", a.Config.DownloadDir, "library", a.Config.LibraryDir)
	return nil
}

// Addr is the bound listen address (valid after Start).
func (a *App) Addr() net.Addr { return a.addr }

// Stop shuts down gracefully, waiting up to timeout for requests to finish.
func (a *App) Stop(timeout time.Duration) error {
	if a.cancel != nil {
		a.cancel()
	}
	var err error
	if a.http != nil {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		err = a.http.Shutdown(ctx)
		<-a.done
	}
	if a.mdns != nil {
		a.mdns.Close()
	}
	if a.dlna != nil {
		a.dlna.Close()
	}
	if a.musicDone != nil {
		<-a.musicDone
	}
	if a.engine != nil {
		if cerr := a.engine.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}
	if a.store != nil {
		if cerr := a.store.Close(); err == nil {
			err = cerr
		}
	}
	a.Log.Info("reelyard stopped")
	return err
}

// announce makes Reelyard findable by its apps on the local network, unless
// it is turned off or only listens on this machine.
func (a *App) announce(srv *api.Server) {
	tcp, ok := a.addr.(*net.TCPAddr)
	if !a.Config.Announce || !ok || tcp.IP.IsLoopback() {
		return
	}
	id := srv.ID()
	r, err := discovery.Start(discovery.Options{
		Instance: srv.Name(), Host: "reelyard-" + id[:min(8, len(id))], Port: tcp.Port,
		TXT:              []string{"id=" + id, "version=" + version.Version, "api=" + strconv.Itoa(api.APIVersion)},
		ExcludeInterface: a.Config.BindInterface, Log: a.Log,
	})
	if err != nil {
		a.Log.Warn("can't announce on the local network; apps will need the address", "err", err)
		return
	}
	a.mdns = r
	a.Log.Info("announced on the local network", "service", discovery.ServiceType, "name", srv.Name())
}

// housekeeping runs periodic cleanup until ctx ends.
func (a *App) housekeeping(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if n, err := a.store.PruneSessions(ctx); err != nil && ctx.Err() == nil {
			a.Log.Warn("prune sessions", "err", err)
		} else if n > 0 {
			a.Log.Debug("pruned expired sessions", "count", n)
		}
		if n, err := a.store.PruneDevices(ctx); err != nil && ctx.Err() == nil {
			a.Log.Warn("prune device pairings", "err", err)
		} else if n > 0 {
			a.Log.Debug("pruned expired device pairings", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
