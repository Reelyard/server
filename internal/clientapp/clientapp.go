// Package clientapp carries the newest Reelyard app for Samsung TVs. A TV app
// can't reinstall itself, so the one installed fetches this script from the
// server, checks its signature and runs it from then on.
//
// The files in tizen/ are built and signed in Reelyard/clients, with
// `npm run release:tv`. Don't edit them: TVs refuse anything else.
package clientapp

import (
	_ "embed"
	"encoding/json"
)

// Tizen is the Samsung TV app: one script whose first line names its version.
//
//go:embed tizen/app.js
var Tizen []byte

//go:embed tizen/app.json
var tizenInfo []byte

// Info describes an app this server carries.
type Info struct {
	Version string `json:"version"`
	// Signature is ECDSA P-256 with SHA-256 over the script, as r and s, in base64.
	Signature string `json:"signature"`
}

// TizenInfo returns the Samsung TV app's version and signature.
func TizenInfo() (Info, error) {
	var i Info
	err := json.Unmarshal(tizenInfo, &i)
	return i, err
}
