package aoscx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseAndPickVersion(t *testing.T) {
	served, err := ParseServedVersions([]byte(`{"latest":{"version":"v10.17"},"v1":{},"v10.08":{},"v10.17":{},"v10.4":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if served[0] != "v10.17" || served[len(served)-1] != "v1" {
		t.Fatalf("not newest first: %v", served)
	}
	if v, err := PickVersion(served); err != nil || v != "v10.17" {
		t.Fatalf("%q %v", v, err)
	}
	if v, _ := PickVersion([]string{"v10.18", "v10.17"}); v != "v10.18" {
		t.Fatalf("want the newest verified, got %q", v)
	}
	if _, err := PickVersion([]string{"v10.08", "v10.20"}); err == nil || !strings.Contains(err.Error(), "v10.08") {
		t.Fatalf("an unverified-only switch must be refused and say what it serves: %v", err)
	}
	for _, bad := range []string{`[]`, `{}`, `{"latest":1}`, `nope`} {
		if _, err := ParseServedVersions([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDiscoverVersionOverPinnedTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest" || r.Method != http.MethodGet {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(`{"latest":{},"v10.17":{},"v10.08":{}}`))
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	v, err := DiscoverVersion(context.Background(), srv.URL, hex.EncodeToString(sum[:]))
	if err != nil || v != "v10.17" {
		t.Fatalf("%q %v", v, err)
	}
	if _, err := DiscoverVersion(context.Background(), srv.URL, strings.Repeat("00", 32)); err == nil {
		t.Fatal("a wrong pin must fail")
	}
}
