package safety

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestReadOnlyTransportBlocksEveryWriteMethod(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	c := &http.Client{Transport: ReadOnlyTransport(nil)}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS", "TRACE", "CONNECT", "post"} {
		req, _ := http.NewRequest(m, srv.URL, nil)
		if _, err := c.Do(req); !errors.Is(err, ErrMutationBlocked) {
			t.Errorf("%s: want ErrMutationBlocked, got %v", m, err)
		}
	}
	if hits != 0 {
		t.Fatalf("server received %d requests from blocked methods", hits)
	}
	for _, m := range []string{"GET", "HEAD"} {
		req, _ := http.NewRequest(m, srv.URL, nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("%s should pass: %v", m, err)
		}
		resp.Body.Close()
	}
}

func TestClassifyNeverRealWrite(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Class
		disp Disposition
	}{
		{"noop", ClassKeepalive, AckVirtual},
		{"setparam", ClassConfig, AckVirtual},
		{"upgrade", ClassLifecycle, AckVirtual},
		{"REBOOT ", ClassLifecycle, AckVirtual},
		{"setdefault", ClassLifecycle, AckVirtual},
		{"provision", ClassLifecycle, AckVirtual},
		{"set-locate", ClassLifecycle, AckVirtual},
		{"rm -rf", ClassUnknown, Reject},
		{"", ClassUnknown, Reject},
	} {
		d := Classify(tc.in)
		if d.Class != tc.want || d.Disposition != tc.disp {
			t.Errorf("%q: got %+v", tc.in, d)
		}
	}
}

func TestSessionPOSTOptionIsNarrow(t *testing.T) {
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits[r.Method+" "+r.URL.Path]++ }))
	defer srv.Close()
	allow := func(r *http.Request) bool { return r.URL.Path == "/rest/v1/login" }
	c := &http.Client{Transport: ReadOnlyTransport(nil, WithSessionPOST(allow))}
	do := func(m, path string) error {
		req, _ := http.NewRequest(m, srv.URL+path+"?username=u&password=SECRETPW", nil)
		resp, err := c.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	if err := do("POST", "/rest/v1/login"); err != nil {
		t.Fatalf("allowed login POST failed: %v", err)
	}
	for _, tc := range []struct{ m, p string }{
		{"POST", "/rest/v1/system/interfaces"}, {"PUT", "/rest/v1/login"}, {"PATCH", "/rest/v1/login"}, {"DELETE", "/rest/v1/login"},
	} {
		err := do(tc.m, tc.p)
		if !errors.Is(err, ErrMutationBlocked) {
			t.Errorf("%s %s must stay blocked, got %v", tc.m, tc.p, err)
		}
		// http.Client wraps every error in *url.Error, which embeds the full
		// URL including the query string. The transport's own error (the
		// inner one) must be clean; callers that put credentials in a query
		// string must unwrap (aoscx.Session does, and tests that).
		var ue *url.Error
		if errors.As(err, &ue) && strings.Contains(ue.Err.Error(), "SECRETPW") {
			t.Errorf("transport error leaks the query string: %v", ue.Err)
		}
	}
	if len(hits) != 1 || hits["POST /rest/v1/login"] != 1 {
		t.Fatalf("server saw %v", hits)
	}
}

func TestObservedControllerCommandsAreVirtualOnly(t *testing.T) {
	for _, c := range []string{"unset-locate", "mesh-halt"} {
		if d := Classify(c); d.Class != ClassLifecycle || d.Disposition != AckVirtual {
			t.Errorf("%s: %+v", c, d)
		}
	}
}
