package connector

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Settings is one source's configuration as the user wrote it: the typed
// fields a connector needs, by name. Credentials are passed as already-read
// strings; the connector never reads files itself.
type Settings map[string]string

// SwitchFactory builds a switch reader from settings.
type SwitchFactory func(ctx context.Context, s Settings) (SwitchReader, error)

// APFactory builds an AP reader from settings.
type APFactory func(ctx context.Context, s Settings) (APReader, error)

// SwitchWriters is the write side of one switch connector: the transports for
// the capabilities it supports (nil means unsupported) and the scope the policy
// enforces. The policy itself (allowlists, audit, read-back, revert) stays in
// the guard; a connector supplies transport only.
type SwitchWriters struct {
	Port  PortWriter
	Link  LinkWriter
	VLAN  VLANWriter
	Scope Scope
	Close func(context.Context)
}

// SwitchWritersFactory builds a switch's writers from the same settings that
// built its reader.
type SwitchWritersFactory func(ctx context.Context, s Settings) (SwitchWriters, error)

// APActions are the one-shot AP and client actions that are not settings:
// locate, kick, and a block list. A vendor that cannot do one leaves the
// capability off (APWriters.Actions nil) and the feature is unavailable for it.
type APActions interface {
	Locate(ctx context.Context, on bool) error
	DisconnectClients(ctx context.Context, macs []string) error
	// SyncBlockedClients makes the AP's block list exactly macs (all other
	// vendor state untouched) and says whether anything had to change.
	SyncBlockedClients(ctx context.Context, macs []string) (changed bool, n int, err error)
}

// APWriters is the write side of one access-point connector: the transports
// for the capabilities it supports (nil means unsupported). The guards
// (writeguard) own the policy; a connector supplies transport only.
type APWriters struct {
	// DeviceID is the vendor's own id of the AP these writers act on.
	DeviceID string
	LED      LEDWriter
	Radio    RadioWriter
	WLAN     WLANWriter
	Actions  APActions
	Close    func(context.Context)
}

// APWritersFactory builds an AP's writers from the same settings that built
// its reader, plus "allow", a comma list of the capabilities wanted (led,
// radio, wlan, wlan-lab, actions); a connector must build only those, so a
// one-shot command never holds more write power than it uses.
type APWritersFactory func(ctx context.Context, s Settings) (APWriters, error)

var (
	apWriters     = map[string]APWritersFactory{}
	regMu         sync.RWMutex
	switches      = map[string]SwitchFactory{}
	aps           = map[string]APFactory{}
	switchWriters = map[string]SwitchWritersFactory{}
)

// RegisterSwitchWriters gives a registered switch type its writers. The type
// must also be registered with RegisterSwitch; a type without writers stays
// read-only.
func RegisterSwitchWriters(name string, f SwitchWritersFactory) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := switchWriters[name]; dup || name == "" {
		panic("connector: duplicate or empty switch writers " + name)
	}
	switchWriters[name] = f
}

// NewSwitchWriters builds the writers registered under a type name.
func NewSwitchWriters(ctx context.Context, typ string, s Settings) (SwitchWriters, error) {
	regMu.RLock()
	f, ok := switchWriters[typ]
	regMu.RUnlock()
	if !ok {
		return SwitchWriters{}, fmt.Errorf("connector: switch type %q has no writers; it is read-only (types with writers: %v)", typ, names(switchWriters))
	}
	return f(ctx, s)
}

// HasSwitchWriters reports whether a switch type can be written.
func HasSwitchWriters(typ string) bool {
	regMu.RLock()
	defer regMu.RUnlock()
	_, ok := switchWriters[typ]
	return ok
}

// RegisterSwitch makes a switch connector available under a source type name
// ("aoscx", "mist-switch", ...). It panics on a duplicate: that is a build
// error, not a runtime condition.
func RegisterSwitch(name string, f SwitchFactory) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := switches[name]; dup || name == "" {
		panic("connector: duplicate or empty switch connector " + name)
	}
	switches[name] = f
}

// RegisterAP is RegisterSwitch for access points ("mist-ap", ...).
func RegisterAP(name string, f APFactory) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := aps[name]; dup || name == "" {
		panic("connector: duplicate or empty AP connector " + name)
	}
	aps[name] = f
}

// NewSwitch builds the switch reader registered under a type name.
func NewSwitch(ctx context.Context, typ string, s Settings) (SwitchReader, error) {
	regMu.RLock()
	f, ok := switches[typ]
	regMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("connector: no switch connector %q (available: %v)", typ, SwitchTypes())
	}
	return f(ctx, s)
}

// NewAP builds the AP reader registered under a type name.
func NewAP(ctx context.Context, typ string, s Settings) (APReader, error) {
	regMu.RLock()
	f, ok := aps[typ]
	regMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("connector: no AP connector %q (available: %v)", typ, APTypes())
	}
	return f(ctx, s)
}

// SwitchTypes lists the registered switch connector names, sorted.
func SwitchTypes() []string { return names(switches) }

// APTypes lists the registered AP connector names, sorted.
func APTypes() []string { return names(aps) }

func names[T any](m map[string]T) []string {
	regMu.RLock()
	defer regMu.RUnlock()
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// WriterTypesHint lists the switch types that have writers, for messages.
func WriterTypesHint() []string { return names(switchWriters) }

// RegisterAPWriters gives a registered AP type its writers. The type must also
// be registered with RegisterAP; a type without writers stays read-only.
func RegisterAPWriters(name string, f APWritersFactory) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := apWriters[name]; dup || name == "" {
		panic("connector: duplicate or empty AP writers " + name)
	}
	apWriters[name] = f
}

// NewAPWriters builds the writers registered under an AP type name.
func NewAPWriters(ctx context.Context, typ string, s Settings) (APWriters, error) {
	regMu.RLock()
	f, ok := apWriters[typ]
	regMu.RUnlock()
	if !ok {
		return APWriters{}, fmt.Errorf("connector: AP type %q has no writers; it is read-only (types with writers: %v)", typ, names(apWriters))
	}
	return f(ctx, s)
}

// HasAPWriters reports whether an AP type can be written.
func HasAPWriters(typ string) bool {
	regMu.RLock()
	defer regMu.RUnlock()
	_, ok := apWriters[typ]
	return ok
}

// Allowed reports whether the "allow" setting names a capability.
func (s Settings) Allowed(capability string) bool {
	for _, c := range strings.Split(s["allow"], ",") {
		if strings.TrimSpace(c) == capability {
			return true
		}
	}
	return false
}
