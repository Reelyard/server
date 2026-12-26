package music

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reelyard/server/internal/store"
)

// Browsers can't play every format a library may hold (Apple Lossless, WMA,
// Monkey's Audio, WavPack, AIFF, DSD). Those songs are converted to FLAC,
// whole, so that seeking works, and the latest ones are kept.

const (
	maxConverted   = 1 << 30 // bytes of converted songs kept
	convertAtOnce  = 2
	convertTimeout = 10 * time.Minute
)

// ErrNoConvert means ffmpeg isn't there to convert a song.
var ErrNoConvert = errors.New("playing this format needs ffmpeg on the server")

type conversion struct {
	done chan struct{}
	err  error
}

// OpenAsFLAC converts a song to FLAC, unless it was lately, and opens the
// result. ctx only limits the wait: a started conversion goes on, so asking
// again finds it further along.
func (s *Service) OpenAsFLAC(ctx context.Context, t *store.MusicTrack) (*os.File, error) {
	if s.ffmpeg == "" || s.o.CacheDir == "" {
		return nil, ErrNoConvert
	}
	src := filepath.Join(s.o.LibraryDir, filepath.FromSlash(t.Path))
	st, err := os.Stat(src)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%d-%d-%d.flac", t.ID, st.Size(), st.ModTime().UnixNano())
	dst := filepath.Join(s.o.CacheDir, name)

	s.convMu.Lock()
	c := s.converting[name]
	if c == nil {
		if f, err := os.Open(dst); err == nil {
			now := time.Now()
			_ = os.Chtimes(dst, now, now) // the least recently played go first
			s.convMu.Unlock()
			return f, nil
		}
		c = &conversion{done: make(chan struct{})}
		s.converting[name] = c
		go func() {
			err := s.convert(t, src, dst)
			s.convMu.Lock()
			c.err = err
			delete(s.converting, name)
			s.trimConverted(name)
			s.convMu.Unlock()
			close(c.done)
		}()
	}
	s.convMu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
	}
	if c.err != nil {
		return nil, c.err
	}
	return os.Open(dst)
}

func (s *Service) convert(t *store.MusicTrack, src, dst string) error {
	s.convSlots <- struct{}{}
	defer func() { <-s.convSlots }()
	if err := os.MkdirAll(s.o.CacheDir, 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), convertTimeout)
	defer cancel()
	args := []string{"-v", "error", "-nostdin", "-y", "-protocol_whitelist", "file", "-i", src,
		"-map", "0:a:0", "-map_metadata", "-1", "-c:a", "flac", "-compression_level", "2"}
	if t.BitDepth <= 16 { // also lossy formats, which decode to more bits than they hold
		args = append(args, "-sample_fmt", "s16")
	}
	if t.SampleRate > 96000 {
		args = append(args, "-ar", "96000")
	}
	tmp := dst + ".part"
	out, err := exec.CommandContext(ctx, s.ffmpeg, append(args, "-f", "flac", tmp)...).CombinedOutput()
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("convert %s: %w: %s", t.Path, err, strings.TrimSpace(string(out[:min(len(out), 500)])))
	}
	return os.Rename(tmp, dst)
}

// trimConverted deletes the converted songs not played for longest until the
// rest fit in maxConverted, but not keep. Caller holds convMu.
func (s *Service) trimConverted(keep string) {
	entries, err := os.ReadDir(s.o.CacheDir)
	if err != nil {
		return
	}
	var files []fs.FileInfo
	var total int64
	for _, e := range entries {
		id, _, _ := strings.Cut(e.Name(), "-")
		if _, err := strconv.Atoi(id); err != nil || !strings.HasSuffix(e.Name(), ".flac") {
			continue // not one of ours, or still being written
		}
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			files = append(files, fi)
			total += fi.Size()
		}
	}
	slices.SortFunc(files, func(a, b fs.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	for _, fi := range files {
		if total <= s.maxConverted {
			return
		}
		if fi.Name() != keep && os.Remove(filepath.Join(s.o.CacheDir, fi.Name())) == nil {
			total -= fi.Size()
		}
	}
}
