package clientapp

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"math/big"
	"regexp"
	"strings"
	"testing"
)

// TVs refuse the app unless all of this holds, and would do so silently.
func TestTizenAppIsSigned(t *testing.T) {
	info, err := TizenInfo()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(Tizen), "/*! reelyard-tv "+info.Version+" */\n") {
		t.Fatalf("app.js doesn't start with version %s: %.40q", info.Version, Tizen)
	}
	// The app holds the public key that its next version is checked with.
	pub := regexp.MustCompile(`MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE[A-Za-z0-9+/]+=*`).Find(Tizen)
	der, err := base64.StdEncoding.DecodeString(string(pub))
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := base64.StdEncoding.DecodeString(info.Signature)
	if err != nil || len(sig) != 64 {
		t.Fatalf("signature: %d bytes, %v", len(sig), err)
	}
	sum := sha256.Sum256(Tizen)
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(key.(*ecdsa.PublicKey), sum[:], r, s) {
		t.Fatal("app.js doesn't match its signature: was it edited, or its line endings changed?")
	}
}
