package safety

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithPUTAdmitsOnlyWhatThePredicateAdmits(t *testing.T) {
	reached := 0
	next := roundTripFunc(func(*http.Request) (*http.Response, error) {
		reached++
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	rt := ReadOnlyTransport(next, WithPUT(func(r *http.Request) bool { return r.URL.Path == "/ok" }))

	try := func(method, path string) error {
		req := httptest.NewRequest(method, "http://h"+path, strings.NewReader("{}"))
		_, err := rt.RoundTrip(req)
		return err
	}
	if err := try(http.MethodPut, "/ok"); err != nil {
		t.Fatalf("PUT admitted by the predicate must pass: %v", err)
	}
	for name, tc := range map[string]struct{ m, p string }{
		"PUT elsewhere": {http.MethodPut, "/nope"},
		"POST":          {http.MethodPost, "/ok"},
		"PATCH":         {http.MethodPatch, "/ok"},
		"DELETE":        {http.MethodDelete, "/ok"},
	} {
		before := reached
		if err := try(tc.m, tc.p); err == nil {
			t.Errorf("%s must be blocked", name)
		}
		if reached != before {
			t.Errorf("%s reached the network", name)
		}
	}
}

func TestPUTBlockedWithoutOption(t *testing.T) {
	rt := ReadOnlyTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("must not reach the network")
		return nil, nil
	}))
	req := httptest.NewRequest(http.MethodPut, "http://h/ok", strings.NewReader("{}"))
	if _, err := rt.RoundTrip(req); err == nil {
		t.Fatal("PUT must be blocked by default")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
