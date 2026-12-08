package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// writeGuardNegativeControl proves, against a throwaway LOCAL server, that the
// transport used for vendor calls refuses every non-GET method except the CX
// session login/logout. Nothing here touches a real system.
func writeGuardNegativeControl() error {
	var hits atomic.Int64
	var lastPath atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		lastPath.Store(r.Method + " " + r.URL.Path)
	}))
	defer srv.Close()
	c := &http.Client{Transport: safety.ReadOnlyTransport(http.DefaultTransport, safety.WithSessionPOST(aoscx.SessionPOSTAllowed("v10.18")))}
	for _, m := range []string{"PUT", "PATCH", "DELETE", "POST"} {
		req, _ := http.NewRequest(m, srv.URL+"/rest/v10.18/system/interfaces/1%2F1%2F1", strings.NewReader("{}"))
		if resp, err := c.Do(req); err == nil {
			resp.Body.Close()
			return fmt.Errorf("a %s was NOT blocked by the read-only transport", m)
		}
	}
	if n := hits.Load(); n != 0 {
		return fmt.Errorf("%d blocked request(s) still reached the server (last: %v)", n, lastPath.Load())
	}
	// near-misses of the session exception stay blocked
	for _, u := range []string{
		"/rest/v10.18/login?username=u&password=p&extra=1",
		"/rest/v10.18/login?username=u",
		"/rest/v10.18/system/interfaces?username=u&password=p",
		"/rest/v10.18/logout?x=1",
	} {
		req, _ := http.NewRequest("POST", srv.URL+u, nil)
		if resp, err := c.Do(req); err == nil {
			resp.Body.Close()
			return fmt.Errorf("a near-miss session POST was NOT blocked: %s", strings.SplitN(u, "?", 2)[0])
		}
	}
	if hits.Load() != 0 {
		return fmt.Errorf("%d blocked request(s) reached the server", hits.Load())
	}
	// the two documented session calls pass
	for _, u := range []string{"/rest/v10.18/login?username=u&password=p", "/rest/v10.18/logout"} {
		req, _ := http.NewRequest("POST", srv.URL+u, nil)
		resp, err := c.Do(req)
		if err != nil {
			return fmt.Errorf("the documented session call %s should be allowed: %v", strings.SplitN(u, "?", 2)[0], err)
		}
		resp.Body.Close()
	}
	if hits.Load() != 2 {
		return fmt.Errorf("expected exactly the 2 session POSTs to pass, saw %d requests", hits.Load())
	}
	return nil
}
