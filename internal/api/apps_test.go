package api

import (
	"encoding/json"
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
