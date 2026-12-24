package api

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/reelyard/server/internal/clientapp"
)

func TestTVAppUpdate(t *testing.T) {
	e := newClientsServer(t)
	// As the TV asks: from a file, and with no token.
	resp, body := get(t, e.srv.URL+"/api/v1/apps/tizen", "Origin", "null")
	var info struct{ Version, Signature, URL string }
	if err := json.Unmarshal([]byte(body), &info); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if info.Version == "" || info.Signature == "" || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("%s %v", body, resp.Header)
	}
	resp, body = get(t, e.srv.URL+info.URL, "Origin", "null")
	if resp.StatusCode != 200 || body != string(clientapp.Tizen) || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("app: %d, %d bytes", resp.StatusCode, len(body))
	}
}

func TestBrowserApp(t *testing.T) {
	e := newClientsServer(t)
	resp, page := get(t, e.srv.URL+"/watch") // redirected to /watch/, which its links are relative to
	if resp.StatusCode != 200 || resp.Request.URL.Path != "/watch/" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("%d at %s, %s", resp.StatusCode, resp.Request.URL, resp.Header.Get("Content-Type"))
	}
	src := regexp.MustCompile(`src="\./(assets/[^"]+\.js)"`).FindStringSubmatch(page)
	if src == nil {
		t.Fatalf("no script in %s", page)
	}
	resp, js := get(t, e.srv.URL+"/watch/"+src[1])
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") || !strings.Contains(js, "Recently added") {
		t.Fatalf("script: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if resp, _ = get(t, e.srv.URL+"/watch/assets/none.js"); resp.StatusCode != 404 {
		t.Fatalf("missing file: %d", resp.StatusCode)
	}
}

func TestAndroidAppUpdate(t *testing.T) {
	e := newClientsServer(t)
	resp, body := get(t, e.srv.URL+"/api/v1/apps/android", "Origin", "https://appassets.androidplatform.net")
	var info struct {
		Version, URL string
		Size         int
	}
	if err := json.Unmarshal([]byte(body), &info); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if info.Version == "" || info.Size != len(clientapp.Android) || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("%s %v", body, resp.Header)
	}
	resp, body = get(t, e.srv.URL+info.URL)
	// The app needs the length, for its progress and to notice a download cut short.
	if resp.StatusCode != 200 || body != string(clientapp.Android) || resp.ContentLength != int64(info.Size) {
		t.Fatalf("app: %d, %d bytes, length %d", resp.StatusCode, len(body), resp.ContentLength)
	}
}
