package api

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reelyard/server/internal/store"
)

// Finding, starting and cancelling replacements. Putting the new file in
// place is the importer's TestReplace.
func TestReplaceMissingAudio(t *testing.T) {
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " not installed")
		}
	}
	old := releasePause
	releasePause = 0
	t.Cleanup(func() { releasePause = old })
	e := newAltServer(t)
	os.MkdirAll(e.lib, 0o755)
	add := func(title string) *store.MediaFile {
		t.Helper()
		if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "sine=duration=2", "-metadata:s:a:0", "language=eng", "-c:a", "mp2",
			filepath.Join(e.lib, title+".mkv")).CombinedOutput(); err != nil {
			t.Skipf("ffmpeg can't make a test file here: %v %s", err, out)
		}
		mf, err := e.st.UpsertMediaFile(t.Context(), &store.MediaFile{TitleType: "movie", TitleID: title, TitleName: title, Path: title + ".mkv", Method: "copy", Resolution: "1080p"})
		if err != nil {
			t.Fatal(err)
		}
		return mf
	}
	a, b := add("tt0063351"), add("tt0063352")

	type view struct {
		Scan     struct{ Running bool }
		Releases releaseRun
		Rows     []checkRow
	}
	call := func(method, path, body string, want int) (view, map[int64]checkRow) {
		t.Helper()
		code, out := e.do(method, "/api/v1"+path+"?audio=pt", body)
		if code != want {
			t.Fatalf("%s %s: %d %v", method, path, code, out)
		}
		var v view
		raw, _ := json.Marshal(out)
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		rows := map[int64]checkRow{}
		for _, r := range v.Rows {
			rows[r.ID] = r
		}
		return v, rows
	}
	settled := func() map[int64]checkRow {
		t.Helper()
		for range 500 {
			if v, rows := call("GET", "/library/check", "", 200); !v.Scan.Running && !v.Releases.Running {
				return rows
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("still running")
		return nil
	}
	call("POST", "/library/check", "", 202)
	settled()

	ids := fmt.Sprintf(`{"ids":[%d,%d]}`, a.ID, b.ID)
	call("POST", "/library/check/replace", ids, 409) // nothing was looked for yet
	call("POST", "/library/check/releases", ids, 202)
	rows := settled()
	if r := rows[a.ID].Release; r == nil || !strings.HasSuffix(r.Name, "-RIGHT") || r.Lower || r.Seeders != 9 {
		t.Fatalf("release: %+v %q", r, rows[a.ID].ReleaseNote)
	}
	if r := rows[b.ID]; r.Release != nil || r.ReleaseNote != "no release with Portuguese audio found" {
		t.Errorf("nothing to find: %+v", r)
	}

	_, rows = call("POST", "/library/check/replace", ids, 202)
	if r := rows[a.ID]; r.Replace == nil || r.Replace["lang"] != "pt" || r.Release != nil || rows[b.ID].Replace != nil {
		t.Fatalf("started: %+v %+v", r, rows[b.ID])
	}
	rep, err := e.st.Replacement(t.Context(), a.ID)
	if err != nil || rep.DownloadID == nil || rep.InfoHash != hash("5") {
		t.Fatalf("replacement: %+v %v", rep, err)
	}
	if d, err := e.st.GetDownload(t.Context(), *rep.DownloadID); err != nil || d.TitleID != "tt0063351" {
		t.Fatalf("download: %+v %v", d, err)
	}

	cancel := fmt.Sprintf("/files/%d/replacement", a.ID)
	if err := e.st.SetReplacement(t.Context(), a.ID, store.ReplaceImporting, ""); err != nil {
		t.Fatal(err)
	}
	call("DELETE", cancel, "", 409) // too late just now
	if err := e.st.SetReplacement(t.Context(), a.ID, store.ReplaceDownloading, ""); err != nil {
		t.Fatal(err)
	}
	if _, rows = call("DELETE", cancel, "", 200); rows[a.ID].Replace != nil {
		t.Errorf("after cancelling: %+v", rows[a.ID])
	}
	if _, err := e.st.GetDownload(t.Context(), *rep.DownloadID); err != store.ErrNotFound {
		t.Errorf("the download is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.lib, a.Path)); err != nil {
		t.Error("the library file is gone")
	}

	// A blocked release isn't found again: the smaller one is next.
	if err := e.st.Block(t.Context(), store.BlockedRelease{InfoHash: hash("5"), ItemID: "tt0063351", Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	call("POST", "/library/check/releases", ids, 202)
	if r := settled()[a.ID].Release; r == nil || !strings.HasSuffix(r.Name, "-SMALL") || !r.Lower {
		t.Errorf("after blocking: %+v", r)
	}
}
