package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestParseUnit(t *testing.T) {
	s := parseUnit("nginx.service", "LoadState=loaded\nActiveState=active\nSubState=running\nNRestarts=3\nStateChangeTimestampMonotonic=5000000\n", 1000)
	if s.ActiveState != "active" || s.SubState != "running" || *s.RestartCount != 3 || s.ChangedAt.Unix() != 1005 {
		t.Fatalf("%+v", s)
	}
	if s := parseUnit("x.service", "LoadState=not-found\nActiveState=inactive\n", 0); s.ActiveState != "not-found" || s.ChangedAt != nil {
		t.Fatalf("%+v", s)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.0.1", "1.0.0", true}, {"1.10.0", "1.9.0", true}, {"1.0.0", "1.0.0", false}, {"0.9.0", "1.0.0", false},
		{"1.0", "1.0.0", false}, {"1.0.0.1", "1.0.0", true}, {"dev", "1.0.0", false}, {"1.0.0", "dev", true}} {
		if newer(c.a, c.b) != c.want {
			t.Errorf("newer(%q, %q) != %v", c.a, c.b, c.want)
		}
	}
}

func TestUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	der, _ := x509.MarshalPKIXPublicKey(pub)
	key := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	binary := []byte("#!/bin/sh\necho 2.0.0\n")
	sig := ed25519.Sign(priv, binary)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Ext(r.URL.Path) == ".sig" {
			w.Write(sig)
			return
		}
		w.Write(binary)
	}))
	defer srv.Close()
	cfg := DefaultConfig()
	cfg.ServerURL = srv.URL
	target := filepath.Join(t.TempDir(), "agent")
	os.WriteFile(target, []byte("old"), 0o755)
	defer func(v string) { Version = v }(Version)

	Version = "3.0.0"
	if ok, err := Update(context.Background(), cfg, key, target); ok || err != nil {
		t.Fatal("downgrade:", ok, err)
	}
	Version = "1.0.0"
	good := sig
	sig = make([]byte, len(sig))
	if ok, err := Update(context.Background(), cfg, key, target); ok || err == nil {
		t.Fatal("bad signature accepted")
	}
	if b, _ := os.ReadFile(target); string(b) != "old" {
		t.Fatal("target changed")
	}
	sig = good
	if ok, err := Update(context.Background(), cfg, key, target); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if b, _ := os.ReadFile(target); string(b) != string(binary) {
		t.Fatal("not replaced")
	}
}
