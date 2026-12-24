package importer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reelyard/server/internal/engine"
	"github.com/reelyard/server/internal/lang"
	"github.com/reelyard/server/internal/release"
	"github.com/reelyard/server/internal/store"
)

// Putting a finished download in the place of a library file that lacks audio
// in a wanted language. The old file stays until the new one has been
// checked and is ready beside it.

// SourceUpload is the source of subtitles the user gave.
const SourceUpload = "Uploaded"

// errLater means that the old file is in use: the import is tried again soon.
var errLater = errors.New("the old file is in use")

// replaceRetry is how long after finding the old file in use to look again.
var replaceRetry = time.Minute

// errUnfit is a release that isn't what it should be: another one is needed.
type errUnfit string

func (e errUnfit) Error() string { return string(e) }

func (im *Importer) replace(ctx context.Context, d *engine.Status, rep *store.Replacement) error {
	old, err := im.o.Store.GetMediaFile(ctx, rep.MediaFileID)
	if err != nil {
		return err
	}
	done, free := func() {}, true
	if r := im.o.Readers; r != nil {
		done, free = r.Claim(old.Path)
	}
	if free {
		defer done()
		if err := im.o.Store.SetReplacement(ctx, old.ID, store.ReplaceImporting, ""); errors.Is(err, store.ErrNotFound) {
			return nil // cancelled just now
		} else if err != nil {
			return err
		}
		_ = im.o.Downloads.SetImport(ctx, d.ID, store.ImportImporting, "")
		err = im.swap(ctx, d, rep, old)
	} else {
		err = errLater
	}
	if err == nil || ctx.Err() != nil { // stopping: it starts over next time
		return err
	}
	var unfit errUnfit
	msg := friendly(err)
	switch {
	case errors.Is(err, errLater):
		_ = im.o.Downloads.SetImport(ctx, d.ID, store.ImportImporting, "")
		_ = im.o.Store.SetReplacement(ctx, old.ID, store.ReplaceWaiting, "")
		time.AfterFunc(replaceRetry, func() { im.Enqueue(d.ID) })
	case errors.As(err, &unfit):
		// The tracker blocks the release and removes the download.
		_ = im.o.Store.SetReplacement(ctx, old.ID, store.ReplaceDownloading, "")
		_ = im.o.Downloads.SetImport(ctx, d.ID, store.ImportRejected, capitalize(msg))
		return nil
	default:
		_ = im.o.Downloads.SetImport(ctx, d.ID, store.ImportFailed, msg)
		_ = im.o.Store.SetReplacement(ctx, old.ID, store.ReplaceFailed, msg)
		im.activity(ctx, "error", "import", d.TitleID, fmt.Sprintf("Couldn't replace %s, so the old file stays: %s", old.TitleName, msg))
	}
	return err
}

func (im *Importer) swap(ctx context.Context, d *engine.Status, rep *store.Replacement, old *store.MediaFile) error {
	watched := func() bool { return im.o.Readers != nil && im.o.Readers.Busy(old.Path) }
	if watched() {
		return errLater
	}
	src, err := im.videoFile(d)
	if err != nil {
		return err
	}
	probe, ok, err := ProbeFile(ctx, src)
	switch {
	case !ok:
		return errors.New("install FFmpeg on the server: without it Reelyard can't check the new file's audio")
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return errUnfit("the video can't be read")
	}
	name := lang.Name(rep.Lang)
	if has, sure := (&AudioInfo{Tracks: probe.AudioTracks}).Has(rep.Lang); !has && sure {
		return errUnfit("it has no " + name + " audio after all")
	} else if !has {
		return errUnfit("its audio doesn't say that it is " + name)
	}
	// Speeds and cuts differ a little; a sample or another video a lot.
	if old.DurationSec > 0 && probe.DurationSec < old.DurationSec*4/5 {
		return errUnfit(fmt.Sprintf("it is only %d minutes long, and the old one %d", probe.DurationSec/60, old.DurationSec/60))
	}

	res := firstNonEmpty(probe.Resolution, release.Parse(d.Name).Resolution)
	rel, err := im.libraryPath(ctx, d, src, res)
	if err != nil {
		return err
	}
	full := func(rel string) string { return filepath.Join(im.o.LibraryDir, filepath.FromSlash(rel)) }
	dst := full(rel)
	taken := func() bool {
		if rel == old.Path {
			return false
		}
		di, err := os.Stat(dst)
		if err != nil {
			return false
		}
		si, err := os.Stat(src)
		return err != nil || !os.SameFile(si, di) // else Reelyard stopped halfway the last time
	}
	if taken() {
		return ErrExists
	}
	tmp := filepath.Join(filepath.Dir(dst), ".reelyard-new-"+strconv.FormatInt(d.ID, 10)+filepath.Ext(dst))
	_ = os.Remove(tmp)
	defer os.Remove(tmp)
	method, _, note, err := placeAudioFirst(ctx, src, tmp, probe, []string{rep.Lang})
	if err != nil {
		return err
	}
	if note != "" {
		im.o.Log.Warn("audio order", "file", src, "err", note)
	}
	if method == MethodRemux {
		p2, _, err := ProbeFile(ctx, tmp)
		if err != nil {
			return err
		}
		probe = p2
	}
	fi, err := os.Stat(tmp)
	if err != nil {
		return err
	}
	hash, _ := OSHash(tmp)
	if watched() {
		return errLater
	}
	if taken() {
		return ErrExists
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// From here on it is finished even if Reelyard is stopping.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	mf := *old
	mf.DownloadID, mf.Path, mf.Size, mf.Method, mf.Resolution = &d.ID, rel, fi.Size(), method, res
	mf.VideoCodec, mf.DurationSec, mf.OSHash = probe.VideoCodec, probe.DurationSec, hash
	mf.AudioLangs, mf.AudioCodecs, mf.EmbeddedSubs, mf.SubTracks = probe.AudioLangs, probe.AudioCodecs, probe.EmbeddedSubs, probe.SubTracks
	if err := im.o.Store.ReplaceMediaFile(ctx, &mf); err != nil {
		if rel != old.Path {
			_ = os.Remove(dst)
		}
		return err
	}
	if rel != old.Path {
		if err := os.Remove(full(old.Path)); err != nil && !errors.Is(err, os.ErrNotExist) {
			im.o.Log.Warn("remove replaced file", "path", old.Path, "err", err)
			im.activity(ctx, "warn", "import", d.TitleID, fmt.Sprintf("Couldn't delete the old file of %s: %s", old.TitleName, old.Path))
		}
		im.moveSubtitles(ctx, old, rel)
	}
	_ = im.o.Downloads.SetImport(ctx, d.ID, store.ImportImported, "")
	im.activity(ctx, "info", "import", d.TitleID, fmt.Sprintf("Replaced %s with a release that has %s audio: %s", old.TitleName, name, d.Name))
	im.o.Log.Info("replaced", "media", old.ID, "download", d.ID, "path", rel, "method", method)
	im.renewSubtitles(ctx, old.ID)
	return nil
}

// moveSubtitles gives the subtitles next to a replaced video the new one's name.
func (im *Importer) moveSubtitles(ctx context.Context, old *store.MediaFile, rel string) {
	stem := func(p string) string { return strings.TrimSuffix(p, path.Ext(p)) + "." }
	from, to := stem(old.Path), stem(rel)
	entries, _ := os.ReadDir(filepath.Join(im.o.LibraryDir, filepath.FromSlash(path.Dir(old.Path))))
	for _, e := range entries {
		was := path.Join(path.Dir(old.Path), e.Name())
		rest, ok := strings.CutPrefix(was, from)
		if !ok || !slices.Contains(subtitleExts, strings.ToLower(strings.TrimPrefix(path.Ext(was), "."))) {
			continue
		}
		dst := filepath.Join(im.o.LibraryDir, filepath.FromSlash(to+rest))
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if err := os.Rename(filepath.Join(im.o.LibraryDir, filepath.FromSlash(was)), dst); err != nil {
			im.o.Log.Warn("move subtitle", "path", was, "err", err)
			continue
		}
		for _, s := range old.Subtitles {
			if s.Path == was {
				_ = im.o.Store.MoveSubtitleFile(ctx, s.ID, to+rest)
			}
		}
	}
}

// renewSubtitles looks for subtitles that fit a replaced video: the suppliers'
// were chosen for the old one, and may be out of step now. Those with nothing
// better, and the user's own, stay.
func (im *Importer) renewSubtitles(ctx context.Context, id int64) {
	mf, err := im.o.Store.GetMediaFile(ctx, id)
	if err != nil {
		return
	}
	if slices.ContainsFunc(mf.Subtitles, func(s store.SubtitleFile) bool { return s.Source != SourceUpload }) {
		cands, _, _, _ := im.ask(ctx, mf)
		for _, s := range mf.Subtitles {
			if s.Source == SourceUpload {
				continue
			}
			tries := slices.DeleteFunc(pick(s.Lang, cands), func(c candidate) bool { return c.Lang != s.Lang })
			for _, c := range tries[:min(3, len(tries))] {
				if srt, err := fetchSubtitle(ctx, im.o.HTTP, c.Sub.URL); err == nil {
					_ = SaveSubtitle(ctx, im.o.Store, im.o.LibraryDir, mf, c.Lang, srt, c.Supplier, c.Sub.ID)
					break
				}
			}
		}
	}
	if _, err := im.Subtitles(ctx, id); err != nil {
		im.o.Log.Warn("subtitles", "media", id, "err", err)
	}
}
