package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reelyard/server/internal/store"
)

// viewerDevice pairs a device and gives it to a viewer who may see titles.
func (e *clientsEnv) viewerDevice(titles ...string) (hdr []string, deviceID, viewerID int64) {
	e.t.Helper()
	v := &store.Viewer{Name: "Kids", Titles: titles}
	if err := e.st.CreateViewer(context.Background(), v); err != nil {
		e.t.Fatal(err)
	}
	tok := e.pair("Kids TV")
	_, body := e.do("GET", "/api/v1/devices", "")
	id := int64(body["devices"].([]any)[0].(map[string]any)["id"].(float64))
	if code, b := e.do("PUT", fmt.Sprintf("/api/v1/devices/%d", id), fmt.Sprintf(`{"viewerId":%d}`, v.ID)); code != 200 {
		e.t.Fatalf("assign: %d %v", code, b)
	}
	return []string{"Authorization", "Bearer " + tok}, id, v.ID
}

func TestViewerDeviceSeesOnlyItsTitles(t *testing.T) {
	e := newClientsServer(t)
	ctx := context.Background()
	film := e.addFile("movie", "tt0000001", "Allowed", "Movies/a.mp4", 100)
	secret := e.addFile("movie", "tt0000002", "Hidden", "Movies/b.mp4", 100)
	ep := e.addFile("series", "tt0000003:1:1", "Show", "TV/c.mp4", 100)
	hdr, _, vid := e.viewerDevice("tt0000001", "tt0000003")
	app := func(m, p, b string) (int, map[string]any) { t.Helper(); return e.app.do(m, p, b, hdr...) }

	code, me := app("GET", "/api/v1/auth/me", "")
	if code != 200 || me["viewer"].(map[string]any)["name"] != "Kids" || me["user"].(map[string]any)["username"] != "Kids" {
		t.Fatalf("me: %d %v", code, me)
	}
	for _, p := range []string{"/api/v1/library/titles", "/api/v1/home"} {
		code, body := app("GET", p, "")
		s := fmt.Sprint(body)
		if code != 200 || !strings.Contains(s, "Allowed") || !strings.Contains(s, "Show") || strings.Contains(s, "Hidden") || strings.Contains(s, "tt0000002") {
			t.Fatalf("%s: %d %s", p, code, s)
		}
	}
	id := func(f *store.MediaFile) string { return fmt.Sprint(f.ID) }
	for _, f := range []*store.MediaFile{film, ep} {
		if code, b := app("POST", "/api/v1/library/"+id(f)+"/play", ""); code != 200 {
			t.Fatalf("play allowed: %d %v", code, b)
		}
	}
	if r, _ := get(t, e.srv.URL+"/api/v1/play/"+id(film), hdr...); r.StatusCode != 200 {
		t.Fatalf("stream allowed: %d", r.StatusCode)
	}

	// A hidden title looks the same as one that isn't there.
	if err := os.WriteFile(filepath.Join(e.lib, "b.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nhi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := e.st.DB.Exec(`INSERT INTO subtitle_files (media_file_id, lang, path, source, created_at) VALUES (?, 'en', 'b.srt', 'x', '2026-01-01T00:00:00Z')`, secret.ID)
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := res.LastInsertId()
	for _, c := range [][3]string{
		{"GET", "/api/v1/library/titles/tt0000002", ""},
		{"POST", "/api/v1/library/" + id(secret) + "/play", ""},
		{"GET", "/api/v1/play/" + id(secret), ""},
		{"GET", fmt.Sprintf("/api/v1/subtitles/%d", sub), ""},
		{"PUT", "/api/v1/progress/tt0000002", `{"watched":true}`},
		{"DELETE", "/api/v1/progress/tt0000002", ""},
	} {
		if code, b := app(c[0], c[1], c[2]); code != 404 {
			t.Errorf("%s %s: %d %v, want 404", c[0], c[1], code, b)
		}
	}
	if r, _ := get(t, e.srv.URL+fmt.Sprintf("/api/v1/subtitles/%d", sub), "Authorization", "Bearer "+e.pair("Mine")); r.StatusCode != 200 {
		t.Fatalf("the account's own device, subtitle: %d", r.StatusCode)
	}

	// Progress is the viewer's own.
	if code, _ := app("PUT", "/api/v1/progress/tt0000001", `{"watched":true}`); code != 200 {
		t.Fatalf("progress: %d", code)
	}
	if ps, _ := e.st.ListProgress(ctx, vid, "", 0); len(ps) != 1 {
		t.Fatalf("viewer's progress: %v", ps)
	}
	if _, b := e.do("GET", "/api/v1/progress", ""); len(b["progress"].([]any)) != 0 {
		t.Fatalf("account's progress changed: %v", b)
	}

	// Taking a title away applies to the next request.
	if err := e.st.SetViewerTitle(ctx, vid, "tt0000001", false); err != nil {
		t.Fatal(err)
	}
	if code, _ := app("POST", "/api/v1/library/"+id(film)+"/play", ""); code != 404 {
		t.Fatalf("play after taking the title away: %d", code)
	}
	if _, b := app("GET", "/api/v1/progress", ""); len(b["progress"].([]any)) != 0 {
		t.Fatalf("progress still lists it: %v", b)
	}
}

// Every route in the source is tried, so a new one is closed to viewers'
// devices until it is listed here on purpose.
func TestViewerDeviceCanOnlyWatch(t *testing.T) {
	e := newClientsServer(t)
	hdr, _, _ := e.viewerDevice()
	open := map[string]bool{
		"GET /api/v1/auth/me": true, "GET /api/v1/home": true,
		"GET /api/v1/library/titles": true, "GET /api/v1/library/titles/{imdb}": true,
		"POST /api/v1/library/{id}/play": true, "GET /api/v1/play/{id}": true, "GET /api/v1/subtitles/{id}": true,
		"GET /api/v1/progress": true, "PUT /api/v1/progress/{item}": true, "DELETE /api/v1/progress/{item}": true,
		"GET /api/v1/library/music": true, "GET /api/v1/library/music/{id}": true, "GET /api/v1/play/music/{id}": true,
		// Public, or opened by a signature.
		"GET /api/v1/library/music/{id}/cover": true,
		"GET /api/v1/health":                   true, "GET /api/v1/setup": true, "POST /api/v1/setup": true, "POST /api/v1/auth/login": true,
		"GET /api/v1/openapi.yaml": true, "GET /api/v1/art/{imdb}/{kind}": true,
		"GET /api/v1/files/{id}/tracks/{stream}": true, "GET /api/v1/apps/tizen": true, "GET /api/v1/apps/tizen/app.js": true,
		"GET /api/v1/apps/android": true, "GET /api/v1/apps/android/Reelyard.apk": true,
	}
	files, _ := filepath.Glob("*.go")
	route := regexp.MustCompile(`mux\.Handle(?:Func)?\("((GET|POST|PUT|PATCH|DELETE) (/api/[^"]+))"`)
	param := regexp.MustCompile(`\{[^}]+\}`)
	n := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil || strings.HasSuffix(f, "_test.go") {
			continue
		}
		for _, m := range route.FindAllStringSubmatch(string(src), -1) {
			if open[m[1]] {
				continue
			}
			n++
			if code, _ := e.app.do(m[2], param.ReplaceAllString(m[3], "1"), "{}", hdr...); code != 403 {
				t.Errorf("%s: %d, want 403", m[1], code)
			}
		}
	}
	if n < 60 {
		t.Fatalf("only %d routes found; has the way they're registered changed?", n)
	}
}

func TestDeviceViewerChanges(t *testing.T) {
	e := newClientsServer(t)
	hdr, id, vid := e.viewerDevice()
	path := fmt.Sprintf("/api/v1/devices/%d", id)
	for body, want := range map[string]int{`{}`: 400, `null`: 400, `{"viewerId":999}`: 400, `{"viewerId":1}`: 400} {
		if code, _ := e.do("PUT", path, body); code != want {
			t.Errorf("PUT %s: %d, want %d", body, code, want)
		}
	}
	if code, _ := e.app.do("GET", "/api/v1/system", "", hdr...); code != 403 {
		t.Fatalf("still the viewer's: %d", code)
	}
	if code, _ := e.do("PUT", "/api/v1/devices/999", `{"viewerId":null}`); code != 404 {
		t.Fatalf("unknown device: %d", code)
	}
	if code, _ := e.do("PUT", path, `{"viewerId":null}`); code != 200 {
		t.Fatalf("back to the account: %d", code)
	}
	if code, _ := e.app.do("GET", "/api/v1/system", "", hdr...); code != 200 {
		t.Fatalf("account's device: %d", code)
	}
	if code, _ := e.do("PUT", path, fmt.Sprintf(`{"viewerId":%d}`, vid)); code != 200 {
		t.Fatalf("back to the viewer: %d", code)
	}
	// Deleting the viewer signs the device out: it must not get the account's rights.
	if code, _ := e.do("DELETE", fmt.Sprintf("/api/v1/viewers/%d", vid), ""); code != 204 {
		t.Fatalf("delete viewer: %d", code)
	}
	if code, _ := e.app.do("GET", "/api/v1/auth/me", "", hdr...); code != 401 {
		t.Fatalf("device of a deleted viewer: %d, want 401", code)
	}

	// Chosen while approving.
	v := &store.Viewer{Name: "Guest", AllTitles: true}
	if err := e.st.CreateViewer(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	_, p := e.app.do("POST", "/api/v1/devices/pair", `{"name":"TV"}`)
	if code, _ := e.do("POST", "/api/v1/devices/approve", fmt.Sprintf(`{"code":%q,"viewerId":999}`, p["code"])); code != 400 {
		t.Fatalf("approve for nobody: %d", code)
	}
	if code, _ := e.do("POST", "/api/v1/devices/approve", fmt.Sprintf(`{"code":%q,"viewerId":%d}`, p["code"], v.ID)); code != 200 {
		t.Fatalf("approve for a viewer: %d", code)
	}
	_, tok := e.app.do("POST", "/api/v1/devices/pair/token", fmt.Sprintf(`{"pollSecret":%q}`, p["pollSecret"]))
	h := []string{"Authorization", "Bearer " + tok["token"].(string)}
	if code, _ := e.app.do("GET", "/api/v1/home", "", h...); code != 200 {
		t.Fatalf("viewer's home: %d", code)
	}
	if code, _ := e.app.do("GET", "/api/v1/downloads", "", h...); code != 403 {
		t.Fatalf("viewer's downloads: %d", code)
	}
}
