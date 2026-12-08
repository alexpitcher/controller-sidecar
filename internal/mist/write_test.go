package mist

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const (
	testSite = "11111111-2222-3333-4444-555555555555"
	testDev  = "00000000-0000-0000-1000-aabbccddeeff"
	otherDev = "00000000-0000-0000-1000-aabbccddeef0"
)

func TestValidLEDBody(t *testing.T) {
	ok := []string{
		`{"led":null}`,
		`{"led":{"enabled":false}}`,
		`{"led":{"enabled":true,"brightness":255}}`,
		`{"led":{"brightness":0}}`,
		`{ "led" : { "enabled" : true } }`,
	}
	bad := []string{
		``, `{}`, `[]`, `null`, `{"led":{}}`, `{"led":true}`, `{"led":"off"}`,
		`{"led":{"enabled":"yes"}}`,
		`{"led":{"enabled":false,"extra":1}}`,
		`{"led":{"brightness":256}}`, `{"led":{"brightness":-1}}`,
		`{"led":{"enabled":false},"name":"x"}`,
		`{"name":"x"}`,
		`{"led":null,"led2":null}`,
		`{"led":{"enabled":false}} {"led":null}`,
		`{"led":{"enabled":false}}garbage`,
	}
	for _, s := range ok {
		if !ValidLEDBody([]byte(s)) {
			t.Errorf("want accepted: %s", s)
		}
	}
	for _, s := range bad {
		if ValidLEDBody([]byte(s)) {
			t.Errorf("want rejected: %s", s)
		}
	}
}

type fakeAPI struct {
	mu   sync.Mutex
	seen []string
}

func (f *fakeAPI) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.seen = append(f.seen, r.Method+" "+r.URL.RequestURI()+" "+string(b))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{}`))
}

func (f *fakeAPI) puts() (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.seen {
		if !strings.HasPrefix(s, "GET ") {
			n++
		}
	}
	return
}

func writeClient(t *testing.T, srv *httptest.Server, allow string) *Client {
	t.Helper()
	c, err := NewClient(Options{BaseURL: srv.URL, Token: "t0ken", SiteID: testSite, AllowLEDWrite: allow})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The transport must refuse everything except the exact LED PUT to the exact
// device, whichever way the request is built.
func TestWriteTransportAdmitsOnlyTheExactLEDPUT(t *testing.T) {
	f := &fakeAPI{}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()
	c := writeClient(t, srv, testDev)
	base := "/api/v1/sites/" + testSite + "/devices/"

	do := func(method, path, body string) error {
		req, _ := http.NewRequestWithContext(context.Background(), method, srv.URL+path, strings.NewReader(body))
		resp, err := c.http.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	allowed := `{"led":{"enabled":false}}`
	if err := do(http.MethodPut, base+testDev, allowed); err != nil {
		t.Fatalf("the exact LED PUT must pass: %v", err)
	}
	for name, tc := range map[string]struct{ method, path, body string }{
		"other device":       {http.MethodPut, base + otherDev, allowed},
		"other site":         {http.MethodPut, "/api/v1/sites/99999999-2222-3333-4444-555555555555/devices/" + testDev, allowed},
		"site setting":       {http.MethodPut, "/api/v1/sites/" + testSite + "/setting", allowed},
		"org path":           {http.MethodPut, "/api/v1/orgs/" + testSite + "/devices/" + testDev, allowed},
		"query string":       {http.MethodPut, base + testDev + "?force=true", allowed},
		"sub path":           {http.MethodPut, base + testDev + "/led", allowed},
		"extra key":          {http.MethodPut, base + testDev, `{"led":{"enabled":false},"name":"x"}`},
		"other key only":     {http.MethodPut, base + testDev, `{"name":"x"}`},
		"nested extra key":   {http.MethodPut, base + testDev, `{"led":{"enabled":false,"x":1}}`},
		"empty body":         {http.MethodPut, base + testDev, ``},
		"brightness too big": {http.MethodPut, base + testDev, `{"led":{"brightness":999}}`},
		"POST":               {http.MethodPost, base + testDev, allowed},
		"PATCH":              {http.MethodPatch, base + testDev, allowed},
		"DELETE":             {http.MethodDelete, base + testDev, ``},
		"encoded traversal":  {http.MethodPut, base + "..%2F" + testDev, allowed},
	} {
		n := f.puts()
		if err := do(tc.method, tc.path, tc.body); err == nil {
			t.Errorf("%s: must be blocked", name)
		}
		if f.puts() != n {
			t.Errorf("%s: the request reached the server", name)
		}
	}
}

func TestReadOnlyClientCannotPUT(t *testing.T) {
	f := &fakeAPI{}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()
	c := writeClient(t, srv, "") // no AllowLEDWrite
	if err := c.PutLED(context.Background(), testDev, []byte(`null`)); err == nil {
		t.Fatal("a client without AllowLEDWrite must not be able to PUT")
	}
	if f.puts() != 0 {
		t.Fatal("nothing may reach the server")
	}
}

func TestAllowLEDWriteMustBeADeviceUUID(t *testing.T) {
	for _, bad := range []string{"x", "../..", testDev + "/led", strings.ToUpper(testDev), ""} {
		if bad == "" {
			continue
		}
		if _, err := NewClient(Options{BaseURL: "http://127.0.0.1:1", Token: "t", SiteID: testSite, AllowLEDWrite: bad}); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestValidRadioBody(t *testing.T) {
	ok := []string{
		`{"radio_config":{"band_5":{"channel":36,"bandwidth":80,"power":null,"disabled":false}}}`,
		`{"radio_config":{"rrm_managed":false,"band_24":{"channel":1},"band_6":{"bandwidth":160}}}`,
		`{"radio_config":{"band_6":{"bandwidth":320}}}`,
	}
	bad := []string{
		`{"radio_config":{"band_5":{"channel":999}}}`,           // out of range
		`{"radio_config":{"band_5":{"bandwidth":55}}}`,          // not a width
		`{"radio_config":{"band_5":{"power":99}}}`,              // too high
		`{"radio_config":{"band_5":{"password":"x"}}}`,          // unknown band key
		`{"radio_config":{"country_code":"GB"}}`,                // unknown top key
		`{"radio_config":{"band_5":{"channel":36}},"name":"x"}`, // extra top-level key
		`{"radio_config":"x"}`, `{"led":{"enabled":true}}`, `{}`, `[]`,
		`{"radio_config":{"band_5":{"disabled":"yes"}}}`,
	}
	for _, b := range ok {
		if !ValidRadioBody([]byte(b)) {
			t.Errorf("should be allowed: %s", b)
		}
	}
	for _, b := range bad {
		if ValidRadioBody([]byte(b)) {
			t.Errorf("must be refused: %s", b)
		}
	}
}
