package aoscx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// VerifiedVersions are the REST versions the project has run against real
// switches (docs/11: v10.18 on the 6300M, v10.17 on the lab 24SR5), newest
// first. Discovery only ever picks from this list.
var VerifiedVersions = []string{"v10.18", "v10.17"}

var versionKey = regexp.MustCompile(`^v\d+(\.\d+)*$`)

// ParseServedVersions reads the body of GET /rest: a JSON object whose keys
// include the versions the switch serves (and a "latest" entry, ignored).
func ParseServedVersions(body []byte) ([]string, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("the switch's /rest reply is not a JSON object: %w", err)
	}
	var out []string
	for k := range m {
		if versionKey.MatchString(k) {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the switch's /rest reply lists no versions")
	}
	sort.Slice(out, func(i, j int) bool { return versionLess(out[j], out[i]) }) // newest first
	return out, nil
}

func versionLess(a, b string) bool {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// PickVersion returns the newest served version that is in VerifiedVersions.
func PickVersion(served []string) (string, error) {
	for _, v := range VerifiedVersions {
		for _, s := range served {
			if s == v {
				return v, nil
			}
		}
	}
	return "", fmt.Errorf("the switch serves %s; this release is verified only against %s", strings.Join(served, ", "), strings.Join(VerifiedVersions, ", "))
}

// DiscoverVersion asks the switch (GET /rest, pinned certificate, no
// credentials) which REST versions it serves and picks the newest verified one.
func DiscoverVersion(ctx context.Context, base, pin string) (string, error) {
	cfg, err := pinnedTLSConfig(pin, nil)
	if err != nil {
		return "", err
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/rest", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET /rest: HTTP %d", resp.StatusCode)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	served, err := ParseServedVersions(b)
	if err != nil {
		return "", err
	}
	return PickVersion(served)
}
