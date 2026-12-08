package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthcheck(t *testing.T) {
	code := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("path %q", r.URL.Path)
		}
		w.WriteHeader(code)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	if err := healthcheckMain([]string{"-addr", addr}); err != nil {
		t.Fatalf("200 should pass: %v", err)
	}
	code = 503
	if err := healthcheckMain([]string{"-addr", addr}); err == nil {
		t.Fatal("503 must fail")
	}
	srv.Close()
	if err := healthcheckMain([]string{"-addr", addr}); err == nil {
		t.Fatal("no listener must fail")
	}
}
