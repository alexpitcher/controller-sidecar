package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestControllerBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		prod      []string
		ack       bool
		want      string // "" = allowed, otherwise a substring of the error
	}{
		{"loopback", "http://127.0.0.1:8080/inform", nil, false, ""},
		{"rfc1918 10/8", "http://10.1.2.3:8080/inform", nil, false, ""},
		{"rfc1918 172.16/12", "http://172.16.5.5:8080/inform", nil, false, ""},
		{"rfc1918 192.168/16", "http://192.168.1.5:8080/inform", nil, false, ""},
		{"link-local", "http://169.254.1.1:8080/inform", nil, false, ""},
		{"public address", "http://8.8.8.8:8080/inform", nil, false, "not on a private or loopback network"},
		{"public with the explicit ack", "http://8.8.8.8:8080/inform", nil, true, ""},
		{"documentation range is not private", "http://192.0.2.10:8080/inform", nil, false, "not on a private"},
		{"listed production IP", "http://10.1.2.3:8080/inform", []string{"10.1.2.3"}, false, "production controller"},
		{"production IP in a longer list", "http://10.1.2.3:8080/inform", []string{"10.9.9.9", " 10.1.2.3 "}, false, "production controller"},
		{"production listing is never overridable", "http://10.1.2.3:8080/inform", []string{"10.1.2.3"}, true, "cannot be overridden"},
		{"production host by name resolves to the target", "http://127.0.0.1:8080/inform", []string{"localhost"}, true, "production controller"},
		{"unresolvable production entry fails closed", "http://10.1.2.3:8080/inform", []string{"no-such-host.invalid"}, false, "cannot resolve"},
		{"another host is fine", "http://10.1.2.3:8080/inform", []string{"10.9.9.9"}, false, ""},
		{"unusable url", "::::", nil, false, "not usable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkControllerBoundary(tc.url, tc.prod, tc.ack)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("must be allowed: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

// End to end: a lab pointed at a listed production controller never informs it.
func TestLabRefusesAListedProductionController(t *testing.T) {
	mini := newMini(t)
	cfg := labConfigFor(t, mini.srv.URL+"/inform")
	b, _ := readFile(cfg)
	// declare the stub's own address as "production"
	host := strings.TrimPrefix(mini.srv.URL, "http://")
	host = host[:strings.LastIndex(host, ":")]
	patched := strings.Replace(b, "production_hosts: []", "production_hosts: [\""+host+"\"]", 1)
	if patched == b {
		t.Fatal("example config must expose production_hosts")
	}
	writeFile(t, cfg, patched)

	o := goodOpts(t)
	o.ConfigPath, o.Duration, o.AckPublicController = cfg, time.Second, true // even with every acknowledgement
	var out bytes.Buffer
	err := runLab(context.Background(), o, &out)
	if err == nil || !strings.Contains(err.Error(), "production controller") {
		t.Fatalf("must refuse: %v", err)
	}
	if n := mini.defaultInforms("USWF001"); n != 0 || mini.latestModel("USWF001") != nil {
		t.Fatalf("the production controller received an inform (%d default-key informs): the check must run BEFORE any device starts", n)
	}
}

func TestProductionHostsConfigValidation(t *testing.T) {
	for _, bad := range []string{`["http://10.0.0.1"]`, `["10.0.0.1/24"]`, `[""]`, `["a b"]`, `["user@host"]`} {
		cfg := labConfigFor(t, "http://127.0.0.1:1/inform")
		b, _ := readFile(cfg)
		writeFile(t, cfg, strings.Replace(b, "production_hosts: []", "production_hosts: "+bad, 1))
		o := goodOpts(t)
		o.ConfigPath = cfg
		if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "production_hosts") {
			t.Errorf("%s must be rejected: %v", bad, err)
		}
	}
	cfg := labConfigFor(t, "http://127.0.0.1:1/inform")
	b, _ := readFile(cfg)
	writeFile(t, cfg, strings.Replace(b, "production_hosts: []", `production_hosts: ["10.0.0.1", "udm.example.invalid", "fe80::1"]`, 1))
	o := goodOpts(t)
	o.ConfigPath = cfg
	if _, err := planLab(o); err != nil {
		t.Errorf("hosts, IPv4 and IPv6 literals are valid: %v", err)
	}
}

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}
