package unifictl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
)

func TestWLANIDsReadsNameToID(t *testing.T) {
	var path string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.Path
		json.NewEncoder(w).Encode(map[string]any{"meta": map[string]string{"rc": "ok"}, "data": []map[string]string{
			{"_id": "5f0000000000000000000001", "name": "Home"}, {"_id": "", "name": "NoID"}}})
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	c, err := NewClient(srv.URL, "default", "k", hex.EncodeToString(sum[:]), "", aoscx.PinnedTLS)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.WLANIDs(context.Background())
	if err != nil || len(got) != 1 || got["Home"] != "5f0000000000000000000001" {
		t.Fatalf("got %v, %v", got, err)
	}
	if path != "GET /proxy/network/api/s/default/rest/wlanconf" {
		t.Fatalf("request was %q, want a read-only GET", path)
	}
}
