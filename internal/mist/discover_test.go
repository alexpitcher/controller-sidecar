package mist

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDiscovererListsSitesAndAPsReadOnly(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Header.Get("Authorization") != "Token tok" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/self":
			w.Write([]byte(`{"privileges":[{"scope":"org","org_id":"o1","name":"Org"}]}`))
		case "/api/v1/orgs/o1/sites":
			w.Write([]byte(`[{"id":"s1","name":"Home"}]`))
		case "/api/v1/sites/s1/stats/devices":
			w.Write([]byte(`[{"mac":"02aabbccdd01","name":"ap","model":"AP47","ip":"192.0.2.12"}]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	d, err := NewDiscoverer(srv.URL, "tok", nil)
	if err != nil {
		t.Fatal(err)
	}
	sites, err := d.Sites(context.Background())
	if err != nil || len(sites) != 1 || sites[0].ID != "s1" || sites[0].Org != "Org" {
		t.Fatalf("%v %+v", err, sites)
	}
	aps, err := d.APs(context.Background(), "s1")
	if err != nil || len(aps) != 1 || aps[0].Model != "AP47" {
		t.Fatalf("%v %+v", err, aps)
	}
	for _, m := range methods {
		if m != "GET" {
			t.Fatal(m)
		}
	}
	bad, _ := NewDiscoverer(srv.URL, "wrong", nil)
	if _, err := bad.Sites(context.Background()); err == nil {
		t.Fatal("a rejected token must be an error")
	}
	if _, err := NewDiscoverer("https://evil.example.com", "tok", nil); err == nil {
		t.Fatal("the token must only go to official Mist hosts")
	}
}

func TestHighestRole(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"privileges":[{"scope":"org","role":"read"},{"scope":"site","role":"write"}]}`, "write"},
		{`{"privileges":[{"scope":"org","role":"read"}]}`, "read"},
		{`{"privileges":[{"scope":"org"}]}`, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(tc.body)) }))
		d, err := NewDiscoverer(srv.URL, "tok", nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.HighestRole(context.Background())
		srv.Close()
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q %v, want %q", tc.body, got, err, tc.want)
		}
	}
}
