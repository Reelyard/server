package music

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reelyard/server/internal/store"
)

func TestOpenAsFLAC(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("needs ffmpeg")
	}
	dir := t.TempDir()
	s := New(Options{LibraryDir: dir, CacheDir: filepath.Join(dir, "cache")})
	song := filepath.Join(dir, "1.m4a")
	if out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "sine=duration=2", "-c:a", "alac", song).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	tr := &store.MusicTrack{ID: 7, Path: "1.m4a", BitDepth: 16, SampleRate: 44100}
	read := func() {
		t.Helper()
		f, err := s.OpenAsFLAC(context.Background(), tr)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		if b, _ := io.ReadAll(f); !strings.HasPrefix(string(b), "fLaC") {
			t.Error("not FLAC")
		}
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(read)
	}
	wg.Wait()
	kept, _ := filepath.Glob(filepath.Join(dir, "cache", "*"))
	if len(kept) != 1 {
		t.Fatalf("kept %v", kept)
	}

	// A changed file is converted again, and the old copy makes room.
	s.maxConverted = 1
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(song, old, old); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(dir, "cache", "notes.txt")
	if err := os.WriteFile(mine, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	read()
	now, _ := filepath.Glob(filepath.Join(dir, "cache", "*.flac"))
	if len(now) != 1 || now[0] == kept[0] {
		t.Fatalf("kept %v, before %v", now, kept)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Fatal("deleted a file that isn't a converted song")
	}

	// Not music: an error, and nothing left behind.
	if err := os.WriteFile(filepath.Join(dir, "2.wma"), []byte("nonsense"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenAsFLAC(context.Background(), &store.MusicTrack{ID: 8, Path: "2.wma"}); err == nil {
		t.Fatal("converted nonsense")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "cache", "8-*")); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	s.ffmpeg = ""
	if _, err := s.OpenAsFLAC(context.Background(), tr); !errors.Is(err, ErrNoConvert) {
		t.Fatal(err)
	}
}
