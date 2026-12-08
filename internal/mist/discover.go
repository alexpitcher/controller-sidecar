package mist

// Read-only discovery for the setup wizard: which sites and APs does this
// token see? Not part of the running service. Every call is a GET sent through
// the read-only transport, and the token only ever goes to an official Mist
// host. If any of this fails the wizard falls back to asking the person to
// type the values, so a Mist API difference cannot block an install.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

type Site struct{ ID, Name, Org string }
type AP struct{ MAC, Name, Model, IP string }

type Discoverer struct {
	base  *url.URL
	token string
	http  *http.Client
}

// NewDiscoverer checks the host exactly as NewClient does. rt is for tests.
func NewDiscoverer(baseURL, token string, rt http.RoundTripper) (*Discoverer, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("mist: bad base URL")
	}
	loop := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"
	if !(u.Scheme == "https" && config.MistHostAllowed(u.Hostname())) && !(u.Scheme == "http" && loop) {
		return nil, errors.New("mist: base URL must be https on an official Mist API host (the token is never sent elsewhere)")
	}
	if token == "" {
		return nil, errors.New("mist: token required")
	}
	return &Discoverer{base: u, token: token, http: &http.Client{Timeout: 20 * time.Second, Transport: safety.ReadOnlyTransport(rt)}}, nil
}

func (d *Discoverer) get(ctx context.Context, path string, q url.Values, out any) error {
	u := *d.base
	u.Path, u.RawQuery = path, q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Token "+d.token)
	req.Header.Set("Accept", "application/json")
	resp, err := d.http.Do(req)
	if err != nil {
		return scrub(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ErrAuth
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mist: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return scrub(err)
	}
	return json.Unmarshal(b, out)
}

// roleRank orders the documented /self privilege roles (admin, write, read,
// helpdesk, installer); an unknown role ranks below all of them.
var roleRank = map[string]int{"admin": 5, "write": 4, "installer": 3, "helpdesk": 2, "read": 1}

// HighestRole returns the strongest privilege role the token holds anywhere
// (read-only GET /api/v1/self); "" when the answer carries none. Used by doctor to
// warn that a read-only token cannot do the Wi-Fi writes of managed mode. The role
// field is from Mist's published API schema, not yet seen in this project's own data.
func (d *Discoverer) HighestRole(ctx context.Context) (string, error) {
	var self struct {
		Privileges []struct {
			Role string `json:"role"`
		} `json:"privileges"`
	}
	if err := d.get(ctx, "/api/v1/self", nil, &self); err != nil {
		return "", err
	}
	best := ""
	for _, p := range self.Privileges {
		if roleRank[p.Role] > roleRank[best] {
			best = p.Role
		}
	}
	return best, nil
}

// Sites lists every site the token can see across its organizations.
func (d *Discoverer) Sites(ctx context.Context) ([]Site, error) {
	var self struct {
		Privileges []struct {
			Scope  string `json:"scope"`
			OrgID  string `json:"org_id"`
			SiteID string `json:"site_id"`
			Name   string `json:"name"`
		} `json:"privileges"`
	}
	if err := d.get(ctx, "/api/v1/self", nil, &self); err != nil {
		return nil, err
	}
	var out []Site
	seenOrg := map[string]bool{}
	for _, p := range self.Privileges {
		switch {
		case p.Scope == "org" && p.OrgID != "" && !seenOrg[p.OrgID]:
			seenOrg[p.OrgID] = true
			var sites []struct{ ID, Name string }
			if err := d.get(ctx, "/api/v1/orgs/"+url.PathEscape(p.OrgID)+"/sites", nil, &sites); err != nil {
				return nil, err
			}
			for _, s := range sites {
				out = append(out, Site{ID: s.ID, Name: s.Name, Org: p.Name})
			}
		case p.Scope == "site" && p.SiteID != "":
			out = append(out, Site{ID: p.SiteID, Name: p.Name})
		}
	}
	return out, nil
}

// APs lists the access points of one site.
func (d *Discoverer) APs(ctx context.Context, siteID string) ([]AP, error) {
	var stats []struct {
		MAC   string `json:"mac"`
		Name  string `json:"name"`
		Model string `json:"model"`
		IP    string `json:"ip"`
	}
	if err := d.get(ctx, "/api/v1/sites/"+url.PathEscape(siteID)+"/stats/devices", url.Values{"type": {"ap"}, "limit": {"100"}}, &stats); err != nil {
		return nil, err
	}
	out := make([]AP, 0, len(stats))
	for _, s := range stats {
		out = append(out, AP{MAC: s.MAC, Name: s.Name, Model: s.Model, IP: s.IP})
	}
	return out, nil
}
