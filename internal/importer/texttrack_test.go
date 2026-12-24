package importer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reelyard/server/internal/store"
)

// withUnknownSubs adds an English subtitle track before and a Portuguese one
// after a track whose format ffmpeg doesn't know.
func withUnknownSubs(t *testing.T, src, dst, cues string) {
	t.Helper()
	srt := filepath.Join(t.TempDir(), "a.srt")
	os.WriteFile(srt, []byte(cues), 0o644)
	out, err := exec.Command("ffmpeg", "-v", "error", "-i", src, "-i", srt, "-map", "0", "-map", "1:0", "-map", "1:0", "-map", "1:0",
		"-c", "copy", "-c:s:0", "ass", "-c:s:2", "ass", "-metadata:s:s:0", "language=eng", "-metadata:s:s:1", "language=fra", "-metadata:s:s:1", "title=Signs",
		"-metadata:s:s:2", "language=por", "-disposition:s:0", "0", "-disposition:s:1", "forced", dst).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg can't make a test file here: %v %s", err, out)
	}
	b, _ := os.ReadFile(dst)
	if bytes.Count(b, []byte("S_TEXT/UTF8")) != 1 {
		t.Fatal("the test file isn't as expected")
	}
	os.WriteFile(dst, bytes.Replace(b, []byte("S_TEXT/UTF8"), []byte("S_TEXT/WVTT"), 1), 0o644)
}

func TestChangeAudioConvertsUnknownSubtitles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw, file := filepath.Join(dir, "raw.mkv"), filepath.Join(dir, "lib", "A.mkv")
	os.MkdirAll(filepath.Dir(file), 0o755)
	makeVideo(t, raw, "rus", "eng")
	withUnknownSubs(t, raw, file, "1\n00:00:00,500 --> 00:00:01,000\n<i>Olá &amp; adeus,\nMarinette</i>\n\n2\n00:00:01,250 --> 00:00:01,750\nTwo\n\n")
	st, err := store.Open(ctx, filepath.Join(dir, "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mf, err := st.UpsertMediaFile(ctx, &store.MediaFile{TitleType: "movie", TitleID: "tt1", Path: "A.mkv", Method: MethodHardlink})
	if err != nil {
		t.Fatal(err)
	}
	info, err := ReadAudio(ctx, file)
	if err != nil || len(info.probe.SubTracks) != 3 || info.probe.SubTracks[1].Text {
		t.Fatalf("ReadAudio = %+v, %v", info, err)
	}
	if err := ChangeAudio(ctx, st, filepath.Dir(file), mf, info.Version, []int{1, 0}, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _, err := ProbeFile(ctx, file)
	if err != nil || got.AudioTracks[0].Lang != "en" || len(got.SubTracks) != 3 {
		t.Fatalf("now: %+v, %v", got, err)
	}
	for i, want := range []store.SubTrack{{Stream: 3, Codec: "ass", Lang: "en", Text: true},
		{Stream: 4, Codec: "subrip", Lang: "fr", Title: "Signs", Text: true, Forced: true}, {Stream: 5, Codec: "ass", Lang: "pt", Text: true}} {
		if got.SubTracks[i] != want {
			t.Errorf("subtitle %d = %+v, want %+v", i, got.SubTracks[i], want)
		}
	}
	srt, err := exec.Command("ffmpeg", "-v", "error", "-i", file, "-map", "0:4", "-c", "copy", "-f", "srt", "-").Output()
	want := "1\n00:00:00,500 --> 00:00:01,000\n<i>Olá & adeus,\nMarinette</i>\n\n2\n00:00:01,250 --> 00:00:01,750\nTwo\n\n"
	if err != nil || string(srt) != want {
		t.Errorf("text = %q, %v", srt, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "lib", ".reelyard-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestChangeAudioRefusesUnreadableSubtitles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw, file := filepath.Join(dir, "raw.mkv"), filepath.Join(dir, "A.mkv")
	makeVideo(t, raw, "rus", "eng")
	withUnknownSubs(t, raw, file, "1\n00:00:00,500 --> 00:00:01,000\nBAD\n\n")
	b, _ := os.ReadFile(file)
	b = bytes.ReplaceAll(b, []byte("BAD"), []byte("\x01\xff\x02"))
	os.WriteFile(file, b, 0o644)
	pr, _, err := ProbeFile(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	err = remuxAudio(ctx, "ffmpeg", file, file, pr, []int{1, 0}, nil, nil)
	if !errors.Is(err, errUnknownSub) {
		t.Fatalf("err = %v", err)
	}
	if now, _ := os.ReadFile(file); !bytes.Equal(now, b) {
		t.Fatal("the file changed")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".reelyard-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestPacketText(t *testing.T) {
	got, ok := packetText("\n00000000: 3c69 3e4a 7573 7420 6120 6e6f 726d 616c  <i>Just a normal\n00000010: 0a0a 2067 3e                             .. g>\n")
	if !ok || got != "<i>Just a normal\n g>" {
		t.Fatalf("packetText = %q, %v", got, ok)
	}
	if _, ok := packetText(strings.Repeat("00000000: 00ff  ..\n", 2)); ok {
		t.Fatal("binary taken as text")
	}
}
