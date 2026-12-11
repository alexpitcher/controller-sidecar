package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/config"
)

// Environment configuration: the same decisions the wizard asks for, given as
// SIDECAR_* variables, so a container needs no config directory and no
// interactive step. What the wizard discovers (REST version, the AP's site,
// model and address) is discovered here too. What the wizard asks a person to
// confirm is an explicit variable: the controller's kind, the certificate
// fingerprints and the write mode.
const (
	EnvController       = "SIDECAR_CONTROLLER"
	EnvControllerKind   = "SIDECAR_CONTROLLER_KIND"
	EnvProdControllers  = "SIDECAR_PRODUCTION_CONTROLLERS"
	EnvSwitchHost       = "SIDECAR_SWITCH_HOST"
	EnvSwitchUser       = "SIDECAR_SWITCH_USER"
	EnvSwitchPassword   = "SIDECAR_SWITCH_PASSWORD"
	EnvSwitchPin        = "SIDECAR_SWITCH_CERT_SHA256"
	EnvSwitchVersion    = "SIDECAR_SWITCH_API_VERSION"
	EnvSwitchIP         = "SIDECAR_SWITCH_IP"
	EnvUplinkPorts      = "SIDECAR_UPLINK_PORTS"
	EnvManagementVLANs  = "SIDECAR_MANAGEMENT_VLANS"
	EnvMistToken        = "SIDECAR_MIST_TOKEN"
	EnvMistHost         = "SIDECAR_MIST_HOST"
	EnvMistSite         = "SIDECAR_MIST_SITE_ID"
	EnvMistAPMAC        = "SIDECAR_MIST_AP_MAC"
	EnvMistAPIP         = "SIDECAR_MIST_AP_IP"
	EnvWriteMode        = "SIDECAR_WRITE_MODE"
	EnvIdentity         = "SIDECAR_IDENTITY"
	EnvManageAP         = "SIDECAR_MANAGE_AP"
	EnvUnifiAPIKey      = "SIDECAR_UNIFI_API_KEY"
	EnvControllerAPIPin = "SIDECAR_CONTROLLER_CERT_SHA256"
)

// envNames is every variable FromEnv reads; the last three may also be given as NAME_FILE.
var envNames = []string{
	EnvController, EnvControllerKind, EnvProdControllers, EnvSwitchHost, EnvSwitchUser, EnvSwitchPin,
	EnvSwitchVersion, EnvSwitchIP, EnvUplinkPorts, EnvManagementVLANs, EnvMistHost, EnvMistSite,
	EnvMistAPMAC, EnvMistAPIP, EnvWriteMode, EnvIdentity, EnvManageAP, EnvControllerAPIPin,
	EnvSwitchPassword, EnvMistToken, EnvUnifiAPIKey,
}

// DiscoveryError marks a start that failed because the switch or Mist did not
// answer a lookup, as opposed to settings that are wrong. The caller may then
// keep running on what the same settings produced last time.
type DiscoveryError struct{ Err error }

func (d *DiscoveryError) Error() string { return d.Err.Error() }
func (d *DiscoveryError) Unwrap() error { return d.Err }

// EnvFingerprint identifies the settings FromEnv would read (secret values
// included, resolved from their files), without revealing them.
func EnvFingerprint(getenv func(string) string) string {
	h := sha256.New()
	for i, k := range envNames {
		v := strings.TrimSpace(getenv(k))
		if i >= len(envNames)-3 {
			v, _ = envSecret(getenv, k)
		}
		fmt.Fprintf(h, "%s=%d:%s\n", k, len(v), v)
	}
	return hex.EncodeToString(h.Sum(nil))
}

var envPort = regexp.MustCompile(`^\d+/\d+/\d+$`)

// EnvConfigured reports whether the environment asks for environment configuration.
func EnvConfigured(getenv func(string) string) bool {
	return strings.TrimSpace(getenv(EnvController)) != ""
}

// envSecret reads NAME, or the first line of the file named by NAME_FILE (a
// Compose or Swarm secret), never both.
func envSecret(getenv func(string) string, name string) (string, error) {
	v, f := strings.TrimSpace(getenv(name)), strings.TrimSpace(getenv(name+"_FILE"))
	switch {
	case v != "" && f != "":
		return "", fmt.Errorf("%s and %s_FILE are both set: use one", name, name)
	case f != "":
		b, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("%s_FILE: %w", name, err)
		}
		first, _, _ := strings.Cut(string(b), "\n")
		if v = strings.TrimSpace(first); v == "" {
			return "", fmt.Errorf("%s_FILE: %s is empty", name, f)
		}
	}
	return v, nil
}

func normMAC(s string) string {
	return strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(s)))
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// FromEnv builds the wizard's Result from SIDECAR_* variables. It uses e only
// for discovery (FetchFingerprint, CXVersion, MistSites, MistAPs); every
// problem with the variables is reported together.
func FromEnv(ctx context.Context, e Env, getenv func(string) string) (*Result, error) {
	get := func(k string) string { return strings.TrimSpace(getenv(k)) }
	var problems []string
	bad := func(f string, a ...any) { problems = append(problems, fmt.Sprintf(f, a...)) }
	r := &Result{}

	// controller
	ctl := get(EnvController)
	if err := validHost(ctl); err != nil || ctl == "" {
		bad("%s must be the UniFi controller's address", EnvController)
	}
	r.InformHost = hostOnly(ctl)
	switch kind := strings.ToLower(get(EnvControllerKind)); kind {
	case "isolated":
		r.ProductionHosts = splitList(get(EnvProdControllers))
		for _, p := range r.ProductionHosts {
			if p == r.InformHost {
				bad("%s lists %s itself: set %s=production if you mean to use it", EnvProdControllers, EnvController, EnvControllerKind)
			}
		}
	case "production":
		r.Production = true
		r.ProductionHosts = []string{r.InformHost}
	default:
		bad("%s must be \"isolated\" (a test controller) or \"production\" (the controller that runs your real network)", EnvControllerKind)
	}

	// switch (optional: an access point can be shown on its own)
	hasSwitch := get(EnvSwitchHost) != ""
	if !hasSwitch {
		for _, k := range []string{EnvSwitchUser, EnvSwitchPin, EnvSwitchVersion, EnvSwitchIP, EnvUplinkPorts} {
			if get(k) != "" {
				bad("%s is set but %s is not", k, EnvSwitchHost)
			}
		}
		if p, _ := envSecret(getenv, EnvSwitchPassword); p != "" {
			bad("%s is set but %s is not", EnvSwitchPassword, EnvSwitchHost)
		}
	}
	var err error
	if hasSwitch {
		r.CXHost = hostOnly(get(EnvSwitchHost))
		if verr := validHost(get(EnvSwitchHost)); verr != nil || r.CXHost == "" {
			bad("%s must be the switch's address", EnvSwitchHost)
		}
		if r.CXUser = get(EnvSwitchUser); r.CXUser == "" {
			r.CXUser = "monitor"
		}
		if r.CXPass, err = envSecret(getenv, EnvSwitchPassword); err != nil {
			bad("%v", err)
		} else if r.CXPass == "" {
			bad("%s (or %s_FILE) must hold the switch user's password", EnvSwitchPassword, EnvSwitchPassword)
		}
		r.CXBase = "https://" + r.CXHost
		r.DeviceIP = r.CXHost
		if ip := get(EnvSwitchIP); ip != "" {
			r.DeviceIP = ip
		}
		if r.CXHost != "" && net.ParseIP(r.DeviceIP) == nil {
			bad("%s must be the IP address the switch shows in UniFi (%s is a name)", EnvSwitchIP, EnvSwitchHost)
		}
		r.UplinkPorts = splitList(get(EnvUplinkPorts))
		for _, p := range r.UplinkPorts {
			if !envPort.MatchString(p) {
				bad("%s entry %q must look like 1/1/25", EnvUplinkPorts, p)
			}
		}
	}
	r.SwitchRealModel = "auto-detected"

	// identity of the personas: unset or "auto" lets the service decide (the
	// device's own MAC on a new install where the source knows it); "virtual"
	// keeps the virtual MACs
	switch id := strings.ToLower(get(EnvIdentity)); id {
	case "", "auto":
	case "virtual":
		r.Identity = "virtual"
	default:
		bad("%s must be auto or virtual", EnvIdentity)
	}

	// write mode
	switch mode := strings.ToLower(get(EnvWriteMode)); mode {
	case "", "read-only":
		r.ReadOnlyOnly = true
	case "dry-run":
		r.ManagedCX = hasSwitch
	case "live":
		r.ManagedCX, r.ManagedApply = hasSwitch, true
	default:
		bad("%s must be read-only, dry-run or live", EnvWriteMode)
	}
	manageAP := false
	if v := get(EnvManageAP); v != "" {
		if manageAP, err = strconv.ParseBool(v); err != nil {
			bad("%s must be true or false", EnvManageAP)
		}
	}
	if v := get(EnvManagementVLANs); v != "" {
		switch {
		case !r.Production:
			bad("%s applies only with %s=production", EnvManagementVLANs, EnvControllerKind)
		default:
			if r.ManagementVLANs, err = parseVLANs(v); err != nil {
				bad("%s: %v", EnvManagementVLANs, err)
			}
		}
	}

	// Mist
	r.MistBase = "https://api.mist.com"
	if h := get(EnvMistHost); h != "" {
		if !config.MistHostAllowed(h) {
			bad("%s %q is not an official Mist API host (one of: %s)", EnvMistHost, h, strings.Join(config.MistHosts, ", "))
		}
		r.MistBase = "https://" + h
	}
	if r.MistToken, err = envSecret(getenv, EnvMistToken); err != nil {
		bad("%v", err)
	}
	apMAC := normMAC(get(EnvMistAPMAC))
	if r.MistToken != "" && len(apMAC) != 12 {
		bad("%s must be the access point's MAC address when %s is set", EnvMistAPMAC, EnvMistToken)
	}
	if r.MistToken == "" && (apMAC != "" || manageAP) {
		bad("%s (or %s_FILE) is needed to show the access point", EnvMistToken, EnvMistToken)
	}
	if !hasSwitch && r.MistToken == "" && apMAC == "" {
		bad("nothing to show: set %s for a switch, %s and %s for an access point, or both", EnvSwitchHost, EnvMistToken, EnvMistAPMAC)
	}
	if !hasSwitch && !r.ReadOnlyOnly && !manageAP {
		bad("%s is %s but there is no switch and %s is not true: nothing could be written", EnvWriteMode, get(EnvWriteMode), EnvManageAP)
	}
	if manageAP && r.ReadOnlyOnly {
		bad("%s=true needs %s=dry-run or live", EnvManageAP, EnvWriteMode)
	}
	r.ManagedAP = manageAP

	// optional: real hostnames in UniFi (production only)
	if r.APIKey, err = envSecret(getenv, EnvUnifiAPIKey); err != nil {
		bad("%v", err)
	}
	if r.APIKey != "" && !r.Production {
		bad("%s applies only with %s=production", EnvUnifiAPIKey, EnvControllerKind)
	}
	if len(problems) > 0 {
		return nil, errors.New("environment configuration:\n  - " + strings.Join(problems, "\n  - "))
	}

	// From here on the network is used: certificates, REST version, the AP.
	if hasSwitch {
		if r.CXPin, err = envPin(ctx, e, getenv, EnvSwitchPin, "switch", net.JoinHostPort(r.CXHost, "443")); err != nil {
			return nil, err
		}
	}
	if r.APIKey != "" {
		if r.APIPin, err = envPin(ctx, e, getenv, EnvControllerAPIPin, "controller", net.JoinHostPort(r.InformHost, "443")); err != nil {
			return nil, err
		}
	}
	if r.CXVersion = get(EnvSwitchVersion); hasSwitch && r.CXVersion == "" {
		vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		r.CXVersion, err = e.CXVersion(vctx, r.CXBase, r.CXPin)
		cancel()
		if err != nil {
			return nil, &DiscoveryError{fmt.Errorf("cannot choose a REST version for the switch: %w (%s names a version yourself, e.g. v10.18)", err, EnvSwitchVersion)}
		}
	}
	if r.MistToken != "" {
		if err := envFindAP(ctx, e, r, apMAC, get(EnvMistSite), get(EnvMistAPIP)); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// envPin returns the configured certificate fingerprint. Without one it fetches
// the certificate the peer presents and refuses with that fingerprint in the
// message: trust on first use, confirmed by a person, as in the wizard.
func envPin(ctx context.Context, e Env, getenv func(string) string, name, what, hostport string) (string, error) {
	if pin := strings.TrimSpace(getenv(name)); pin != "" {
		return pin, nil
	}
	fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fp, subj, err := e.FetchFingerprint(fctx, hostport)
	if err != nil {
		return "", fmt.Errorf("%s is not set and the %s's HTTPS interface at %s cannot be reached to show its certificate: %w", name, what, hostport, err)
	}
	return "", fmt.Errorf("%s is not set. The %s at %s presented the certificate %s with SHA-256 fingerprint\n\n    %s\n\nCheck it against the %s itself, then set %s to that value and start again", name, what, hostport, subj, fp, what, name)
}

// envFindAP fills the AP's site, model and address from Mist: in the given
// site, or in every site the token can see.
func envFindAP(ctx context.Context, e Env, r *Result, apMAC, site, ip string) error {
	sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	sites := []string{site}
	if site == "" {
		found, err := e.MistSites(sctx, r.MistBase, r.MistToken)
		if err != nil {
			return &DiscoveryError{fmt.Errorf("cannot list your Mist sites: %w (set %s and %s to skip the search)", err, EnvMistSite, EnvMistAPIP)}
		}
		sites = sites[:0]
		for _, s := range found {
			sites = append(sites, s.ID)
		}
	}
	var lastErr error
	for _, id := range sites {
		aps, err := e.MistAPs(sctx, r.MistBase, r.MistToken, id)
		if err != nil {
			lastErr = err
			continue
		}
		for _, ap := range aps {
			if normMAC(ap.MAC) != apMAC {
				continue
			}
			if _, err := catalog.ChooseAP(ap.Model); err != nil {
				return fmt.Errorf("the access point %s is a %s: %w", apMAC, ap.Model, err)
			}
			r.MistSite, r.APMAC, r.APModel, r.APIP = id, apMAC, ap.Model, ap.IP
			if ip != "" {
				r.APIP = ip
			}
			if net.ParseIP(r.APIP) == nil {
				return fmt.Errorf("Mist reports no IP address for the access point: set %s", EnvMistAPIP)
			}
			return nil
		}
	}
	if site != "" && lastErr != nil && net.ParseIP(ip) != nil {
		// The site could not be listed but everything needed was given by hand.
		r.MistSite, r.APMAC, r.APIP = site, apMAC, ip
		return nil
	}
	if lastErr != nil {
		return &DiscoveryError{fmt.Errorf("the access point %s was not found; Mist answered: %w", apMAC, lastErr)}
	}
	return fmt.Errorf("the access point %s (%s) was not found in the Mist site(s) this token can see", apMAC, EnvMistAPMAC)
}
