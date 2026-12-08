package emu

// controller-sidecar addition: controller-command accounting and the inform-URL
// guard (docs/07 M0 gate: "all controller-origin commands logged by type";
// docs/07 M4 / D-008: directed inform only).

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// replyName returns the name a controller reply is accounted under: the cmd
// for _type "cmd", otherwise the _type ("setparam", "setstate", "noop",
// "upgrade", ...). Undecodable replies are accounted as "(undecodable)".
func replyName(body []byte) string {
	var r struct {
		Type string `json:"_type"`
		Cmd  string `json:"cmd"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "(undecodable)"
	}
	if r.Type == "cmd" && r.Cmd != "" {
		return r.Cmd
	}
	if r.Type == "" {
		return "(untyped)"
	}
	return r.Type
}

// recordCommand counts a reply by name and returns a log line for replies that
// deserve one (lifecycle and unknown; keepalive and config are counted
// silently). Caller holds d.mu.
func (d *device) recordCommand(body []byte) string {
	name := replyName(body)
	if d.cmdCounts == nil {
		d.cmdCounts = map[string]int{}
	}
	d.cmdCounts[name]++
	dec := safety.Classify(name)
	switch dec.Class {
	case safety.ClassLifecycle, safety.ClassUnknown:
		return fmt.Sprintf("%s: controller command %q class=%s disposition=%s (answered to the controller as done; this line itself touches no real device, a managed-mode handler logs its own APPLIED line if it acts)",
			d.spec.MAC, name, dec.Class, dec.Disposition)
	}
	return ""
}

// CommandCounts returns how many controller replies of each name a device has
// received. ok=false for an unknown device.
func (e *Emu) CommandCounts(mac string) (map[string]int, bool) {
	norm, err := normalizeMAC(mac)
	if err != nil {
		return nil, false
	}
	e.mu.Lock()
	d, ok := e.devices[norm]
	e.mu.Unlock()
	if !ok {
		return nil, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]int, len(d.cmdCounts))
	for k, v := range d.cmdCounts {
		out[k] = v
	}
	return out, true
}

// WithAllowedInformURLs permits a controller's set-adopt to point the device at
// these EXACT additional URLs (scheme, host, port and path all compared after
// normalization). By default only the URL passed to New is allowed, so a
// controller (or anything impersonating it) cannot move a synthetic device to a
// different listener, another port, or another system such as a production
// controller.
func WithAllowedInformURLs(urls ...string) Option {
	return func(e *Emu) { e.extraURLs = append(e.extraURLs, urls...) }
}

// normalizeInformURL reduces a URL to scheme://host:port/path, lowercase host,
// default port made explicit, cleaned path. ok=false for anything that is not a
// plain http(s) URL (credentials, query, fragment, empty host, bad port).
func normalizeInformURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.Hostname() == "" {
		return "", false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", false
	}
	p := path.Clean("/" + strings.TrimPrefix(u.Path, "/"))
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port) + p, true
}

// informURLAllowed implements the guard: the candidate must normalize to
// exactly the configured controller URL or to an explicitly allowed one.
func (e *Emu) informURLAllowed(raw string) bool {
	got, ok := normalizeInformURL(raw)
	if !ok {
		return false
	}
	if base, ok := normalizeInformURL(e.informURL); ok && base == got {
		return true
	}
	for _, x := range e.extraURLs {
		if n, ok := normalizeInformURL(x); ok && n == got {
			return true
		}
	}
	return false
}

func logLine(l string) {
	if l != "" {
		log.Print(l)
	}
}
