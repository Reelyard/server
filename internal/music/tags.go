package music

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/reelyard/server/internal/importer"
)

// audioExts are the music files Reelyard keeps in its library.
var audioExts = map[string]bool{
	".flac": true, ".mp3": true, ".m4a": true, ".aac": true, ".ogg": true, ".oga": true, ".opus": true,
	".wav": true, ".aif": true, ".aiff": true, ".wma": true, ".ape": true, ".wv": true, ".dsf": true, ".mka": true,
}

func isAudio(name string) bool { return audioExts[strings.ToLower(filepath.Ext(name))] }

// Tags are what a music file says about itself.
type Tags struct {
	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Year        int
	Track, Disc int
	Discs       int // how many discs the album has, when stated
	Compilation bool
	// ReleaseGroup is the album's MusicBrainz id.
	ReleaseGroup string

	DurationSec int
	Codec       string
	Bitrate     int
	SampleRate  int
	BitDepth    int
	// Picture is the codec of the embedded cover ("" when there is none).
	Picture string
}

// probeTags reads a file's tags and format with ffprobe.
func probeTags(ctx context.Context, ffprobe, file string) (*Tags, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-print_format", "json", "-show_format", "-show_streams", file).Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	return parseProbe(out)
}

func parseProbe(out []byte) (*Tags, error) {
	var body struct {
		Streams []struct {
			CodecType   string            `json:"codec_type"`
			CodecName   string            `json:"codec_name"`
			SampleRate  string            `json:"sample_rate"`
			BitRate     string            `json:"bit_rate"`
			Bits        int               `json:"bits_per_sample"`
			RawBits     string            `json:"bits_per_raw_sample"`
			Tags        map[string]string `json:"tags"`
			Disposition struct {
				AttachedPic int `json:"attached_pic"`
			} `json:"disposition"`
		} `json:"streams"`
		Format struct {
			Duration string            `json:"duration"`
			BitRate  string            `json:"bit_rate"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		return nil, fmt.Errorf("ffprobe output: %w", err)
	}
	t := &Tags{}
	tags := map[string]string{}
	add := func(m map[string]string) {
		for k, v := range m {
			k = tagKey(k)
			if v = strings.TrimSpace(strings.ToValidUTF8(v, "")); v != "" && tags[k] == "" {
				tags[k] = v
			}
		}
	}
	add(body.Format.Tags)
	for _, s := range body.Streams {
		switch {
		case s.CodecType == "audio" && t.Codec == "":
			t.Codec = s.CodecName
			t.SampleRate = atoi(s.SampleRate)
			t.BitDepth = max(s.Bits, atoi(s.RawBits))
			t.Bitrate = atoi(s.BitRate)
			add(s.Tags) // Ogg and Opus keep their tags on the stream
		case s.CodecType == "video" && s.Disposition.AttachedPic == 1 && t.Picture == "":
			t.Picture = s.CodecName
		}
	}
	if t.Codec == "" {
		return nil, fmt.Errorf("no audio in the file")
	}
	if t.Bitrate == 0 {
		t.Bitrate = atoi(body.Format.BitRate)
	}
	if d, err := strconv.ParseFloat(body.Format.Duration, 64); err == nil {
		t.DurationSec = int(d + 0.5)
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if tags[k] != "" {
				return tags[k]
			}
		}
		return ""
	}
	t.Title = first("title")
	t.Artist = first("artist")
	t.AlbumArtist = first("albumartist")
	t.Album = first("album")
	// The year an album first came out, before that of its reissue.
	for _, k := range []string{"originalyear", "originaldate", "tdor", "tory", "date", "year"} {
		if y := importer.YearFrom(tags[k]); y > 0 {
			t.Year = y
			break
		}
	}
	t.Track, _ = numberOf(first("track", "tracknumber"))
	t.Disc, t.Discs = numberOf(first("disc", "discnumber"))
	if t.Discs == 0 {
		t.Discs = atoi(first("disctotal", "totaldiscs"))
	}
	t.Compilation = first("compilation") == "1"
	if id := strings.ToLower(first("musicbrainzreleasegroupid")); mbid.MatchString(id) {
		t.ReleaseGroup = id
	}
	return t, nil
}

var mbid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// tagKey makes "ALBUM ARTIST", "album_artist" and "AlbumArtist" the same.
func tagKey(k string) string {
	return strings.NewReplacer("_", "", " ", "", "-", "").Replace(strings.ToLower(k))
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return max(n, 0)
}

// numberOf reads "3" and "3/12".
func numberOf(s string) (n, of int) {
	a, b, _ := strings.Cut(s, "/")
	return atoi(a), atoi(b)
}

// saveEmbedded writes a file's embedded cover into dir and returns its name.
func saveEmbedded(ctx context.Context, ffmpeg, file, codec, dir string) (string, error) {
	ext := map[string]string{"mjpeg": ".jpg", "png": ".png"}[codec]
	if ffmpeg == "" || ext == "" {
		return "", fmt.Errorf("can't extract a %s cover", codec)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin", "-i", file, "-map", "0:v:0", "-frames:v", "1",
		"-c", "copy", "-f", "image2pipe", "-").Output()
	if err != nil {
		return "", fmt.Errorf("ffmpeg: %w", err)
	}
	return saveCover(out, ext, dir)
}

// saveCover writes a picture as cover.jpg or cover.png, never over a file
// that is already there.
func saveCover(b []byte, ext, dir string) (string, error) {
	if len(b) == 0 {
		return "", fmt.Errorf("the cover is empty")
	}
	tmp, err := os.CreateTemp(dir, ".reelyard-cover-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	_ = os.Chmod(tmp.Name(), 0o644)
	name := "cover" + ext
	dst := filepath.Join(dir, name)
	if _, err := os.Lstat(dst); err == nil {
		return "", os.ErrExist
	}
	return name, os.Rename(tmp.Name(), dst)
}
