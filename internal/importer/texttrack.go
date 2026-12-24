package importer

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Some MKVs have subtitles ffmpeg doesn't know, WebVTT as mkvmerge writes it
// above all. It refuses to copy such a track, and with it the whole file.
// ffprobe can still read the text, so the copy gets it as SRT instead.

// textTrack is a subtitle track that goes into the copy as an SRT file.
type textTrack struct {
	stream      int    // its place in the video
	file        string // the SRT
	lang, title string // as tagged in the video
	disposition string // ffmpeg's way to write its flags
}

var errUnknownSub = errors.New("the video has a subtitle track in a format Reelyard can't copy")

// maxTextTrack is how much ffprobe may say about one track: many times what
// a film's text needs, and little enough to notice pictures early.
var maxTextTrack int64 = 64 << 20

// convertUnknownSubs writes the subtitle tracks of src that ffmpeg can't copy
// as SRT files in dir. The caller removes them, also after an error.
func convertUnknownSubs(ctx context.Context, src, dir string, pr Probe) ([]textTrack, error) {
	var out []textTrack
	if !strings.EqualFold(filepath.Ext(src), ".mkv") {
		return nil, nil
	}
	for _, t := range pr.SubTracks {
		if t.Codec != "" && t.Codec != "none" && t.Codec != "unknown" {
			continue
		}
		tt, srt, err := readTextTrack(ctx, src, t.Stream)
		if err != nil {
			return out, err
		}
		f, err := os.CreateTemp(dir, ".reelyard-remux-*.srt")
		if err != nil {
			return out, err
		}
		tt.file = f.Name()
		out = append(out, tt)
		_, err = f.Write(srt)
		if err = errors.Join(err, f.Close()); err != nil {
			return out, err
		}
	}
	return out, nil
}

// readTextTrack reads one subtitle track through ffprobe, as SRT. ffprobe
// goes through the whole video for it.
func readTextTrack(ctx context.Context, src string, stream int) (tt textTrack, srt []byte, err error) {
	tt.stream = stream
	bin, err := exec.LookPath("ffprobe")
	if err != nil {
		return tt, nil, err
	}
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(pctx, bin, "-v", "error", "-select_streams", strconv.Itoa(stream), "-show_data", "-print_format", "json",
		"-show_entries", "packet=pts_time,duration_time,data:stream=index:stream_tags=language,title:stream_disposition:format=start_time", src)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return tt, nil, err
	}
	if err := cmd.Start(); err != nil {
		return tt, nil, err
	}
	b, rerr := io.ReadAll(io.LimitReader(pipe, maxTextTrack+1))
	if int64(len(b)) > maxTextTrack {
		cancel()
		_ = cmd.Wait()
		return tt, nil, errUnknownSub
	}
	if err := errors.Join(rerr, cmd.Wait()); err != nil {
		if ctx.Err() != nil {
			return tt, nil, ctx.Err()
		}
		return tt, nil, fmt.Errorf("ffprobe: %w", err)
	}
	var body struct {
		Packets []struct {
			At   string `json:"pts_time"`
			Long string `json:"duration_time"`
			Data string `json:"data"`
		} `json:"packets"`
		Streams []struct {
			Tags struct {
				Language string `json:"language"`
				Title    string `json:"title"`
			} `json:"tags"`
			Disposition map[string]int `json:"disposition"`
		} `json:"streams"`
		Format struct {
			Start string `json:"start_time"`
		} `json:"format"`
	}
	if err := json.Unmarshal(b, &body); err != nil {
		return tt, nil, fmt.Errorf("ffprobe output: %w", err)
	}
	if len(body.Streams) != 1 {
		return tt, nil, errUnknownSub
	}
	s := body.Streams[0]
	tt.lang, tt.title = s.Tags.Language, s.Tags.Title
	var flags []string
	for _, f := range []string{"default", "forced", "hearing_impaired", "visual_impaired", "original", "comment"} {
		if s.Disposition[f] == 1 {
			flags = append(flags, f)
		}
	}
	tt.disposition = "0"
	if len(flags) > 0 {
		tt.disposition = strings.Join(flags, "+")
	}

	// ffmpeg makes the copy start at 0.
	start, _ := strconv.ParseFloat(body.Format.Start, 64)
	vtt := strings.Builder{}
	vtt.WriteString("WEBVTT\n\n")
	for i, p := range body.Packets {
		text, ok := packetText(p.Data)
		at, err := strconv.ParseFloat(p.At, 64)
		if !ok || err != nil {
			return tt, nil, errUnknownSub
		}
		long, _ := strconv.ParseFloat(p.Long, 64)
		if long <= 0 { // it doesn't say: until the next one, at most 5 seconds
			long = 5
			if i+1 < len(body.Packets) {
				if next, err := strconv.ParseFloat(body.Packets[i+1].At, 64); err == nil && next > at {
					long = min(long, next-at)
				}
			}
		}
		if text != "" {
			fmt.Fprintf(&vtt, "%s --> %s\n%s\n\n", vttClock(at-start), vttClock(at-start+long), text)
		}
	}
	srt, err = ToSRT([]byte(vtt.String()))
	if err != nil {
		return tt, nil, errUnknownSub
	}
	return tt, []byte(html.UnescapeString(string(srt))), nil
}

func vttClock(sec float64) string {
	ms := max(int(sec*1000+0.5), 0)
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

// packetText decodes ffprobe's hex dump of a packet, "00000000: 3c69 3e49  <i>I"
// per line, without empty lines. ok is false when it isn't text.
func packetText(dump string) (text string, ok bool) {
	var b []byte
	for _, l := range strings.Split(dump, "\n") {
		_, l, found := strings.Cut(l, ": ")
		if !found {
			continue
		}
		h, err := hex.DecodeString(strings.ReplaceAll(l[:min(len(l), 40)], " ", ""))
		if err != nil {
			return "", false
		}
		b = append(b, h...)
	}
	s := strings.ReplaceAll(strings.TrimRight(string(b), "\x00"), "\r", "")
	if !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return "", false
	}
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n"), true
}
