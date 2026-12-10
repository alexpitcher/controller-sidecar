package connector

import (
	"context"
	"encoding/json"
	"errors"
)

// PortSetting names one per-port setting a switch connector can change.
type PortSetting string

const (
	SettingAdmin       PortSetting = "admin"       // "up" | "down"
	SettingDescription PortSetting = "description" // free text
	SettingPoE         PortSetting = "poe"         // "on" | "off"
)

// PortWriter is the transport half of managed-mode port writes. It is
// deliberately thin: the POLICY (which ports and values are allowed, audit,
// intent record, read-back comparison, revert on mismatch, "drift is log-only")
// lives in internal/writeguard and is the same for every vendor. A connector
// only knows how to read one setting and how to send one change.
//
// A connector that cannot do a setting returns ErrUnsupported for it; managed
// mode for that setting is then unavailable on that hardware. It never fails
// open and never pretends a write happened.
type PortWriter interface {
	Vendor() string
	// ReadPortSetting returns the current value in the neutral vocabulary
	// above. An unreadable value is an error, never a guess.
	ReadPortSetting(ctx context.Context, port string, s PortSetting) (string, error)
	// WritePortSetting sends one change. It does not verify; the guard reads
	// back. A transport that refuses the request before sending it returns an
	// error wrapping safety.ErrMutationBlocked so the guard knows nothing changed.
	WritePortSetting(ctx context.Context, port string, s PortSetting, value string) error
}

// LinkState is what a port says about its link: what it can do, its current
// state, and the vendor's stored configuration kept verbatim so a change can be
// undone exactly.
type LinkState struct {
	// Saved is the vendor's own stored link configuration, opaque to the guard
	// ("null" when none). It is persisted by the guard and handed back to
	// RestoreLink.
	Saved json.RawMessage
	// Speeds are the speeds (Mb/s, as decimal strings) the port supports.
	Speeds map[string]bool
	// Forced are the forced modes the hardware honours, "100-full" form.
	Forced map[string]bool
	Up     bool
	Mbps   int64 // 0 when not reported
}

// LinkSetting is what to write: autonegotiation on/off, the speed list, and a
// duplex ("" = not written). The guard decides it from LinkState; the
// connector only stores it.
type LinkSetting struct {
	Autoneg, Speeds, Duplex string
}

// LinkWriter is the transport half of managed-mode link speed writes.
type LinkWriter interface {
	Vendor() string
	ReadLink(ctx context.Context, port string) (LinkState, error)
	WriteLink(ctx context.Context, port string, s LinkSetting) error
	// LinkMatches reports whether a read-back state shows the setting applied.
	LinkMatches(st LinkState, s LinkSetting) bool
	// RestoreLink puts a saved configuration back (resetting to the device
	// default first where that is the only clean way) and verifies nothing:
	// the guard reads back with ReadLink and compares with LinkEquivalent.
	RestoreLink(ctx context.Context, port string, saved json.RawMessage) error
	// LinkEquivalent compares two saved configurations as the device would
	// (a missing config equals an empty one).
	LinkEquivalent(a, b json.RawMessage) bool
}

// PortVLANState is one port's VLAN membership in neutral terms, plus the
// vendor's stored properties verbatim for an exact undo.
type PortVLANState struct {
	Native int   // untagged/native VLAN (0 = none known)
	Tagged []int // tagged member VLANs
	// Saved holds the vendor's own VLAN properties exactly as read, opaque to
	// the guard; it is persisted and handed back to RestorePortVLAN.
	Saved map[string]json.RawMessage
}

// VLANWriter is the transport half of managed-mode VLAN writes (the VLAN
// table and per-port membership). The guard owns the policy (allowed ports and
// VLAN range, the project's name prefix, audit, verified revert); the
// connector owns the vendor's representation.
type VLANWriter interface {
	Vendor() string

	// VLAN table.
	ReadVLAN(ctx context.Context, id int) (name string, exists bool, err error)
	CreateVLAN(ctx context.Context, id int, name string) error
	DeleteVLAN(ctx context.Context, id int) error
	// VLANUsers lists the ports that use the VLAN as native or tagged.
	VLANUsers(ctx context.Context, id int) ([]string, error)

	// Port membership. mode is "access" (make id the port's untagged VLAN) or
	// "trunk-add" (add id as a tagged member beside the native VLAN) or
	// "trunk-remove" (take id out of the tagged members; every other member must
	// stay on the port throughout, never dropped and re-added).
	ReadPortVLAN(ctx context.Context, port string) (PortVLANState, error)
	// PlanPortVLAN reports whether the port already satisfies the request.
	PlanPortVLAN(cur PortVLANState, mode string, id int) (noop bool)
	ApplyPortVLAN(ctx context.Context, port string, cur PortVLANState, mode string, id int) error
	// PortVLANApplied reports whether a read-back shows the request applied.
	PortVLANApplied(got PortVLANState, mode string, id int) bool
	// RestorePortVLAN puts the saved properties back exactly; the guard then
	// reads back and compares with PortVLANRestored.
	RestorePortVLAN(ctx context.Context, port string, saved map[string]json.RawMessage) error
	PortVLANRestored(got PortVLANState, saved map[string]json.RawMessage) bool
}

// LEDState is one AP's indicator-LED setting in neutral terms.
type LEDState struct {
	// On is what the device itself is set to; nil when it has no setting of
	// its own or the value cannot be read.
	On *bool
	// Explicit reports that the device carries its own setting (not inherited).
	Explicit bool
	// Describe is the device's own setting as text, for the audit record.
	Describe string
	// Undoable reports that this state can be put back exactly: the device has
	// its own setting, or the inherited value is known and verified. The guard
	// refuses to write when it is false.
	Undoable bool
	// Snapshot is the vendor's whole device configuration, for the backup file.
	Snapshot json.RawMessage
	// Saved is opaque to the guard; it is handed back to RestoreLED.
	Saved map[string]json.RawMessage
}

// LEDWriter is the transport half of managed-mode AP LED writes. The guard
// owns policy, audit, backup, read-back and revert; the connector owns the
// vendor's request shapes and its inheritance semantics.
type LEDWriter interface {
	Vendor() string
	ReadLED(ctx context.Context) (LEDState, error)
	WriteLED(ctx context.Context, on bool) error
	// OthersChanged lists settings other than the LED that differ between two
	// reads (names only), proving the write did not touch anything else.
	OthersChanged(before, after LEDState) []string
	// SameLED reports whether two reads carry the same LED setting.
	SameLED(a, b LEDState) bool
	// RestoreLED puts the LED back as in before, then reads back and compares.
	// overrideLeft is true when the vendor cannot remove a setting the write
	// created and an explicit equal value was written instead.
	RestoreLED(ctx context.Context, before LEDState) (overrideLeft bool, err error)
	// LiveLED reports the state the device itself shows (informational).
	LiveLED(ctx context.Context) (on bool, ok bool)
}

// RadioState is one AP's setting for one band in neutral terms.
type RadioState struct {
	// Explicit reports that the device carries its own radio settings.
	Explicit bool
	// Managed reports that automatic radio management owns the radio, so
	// manual values are ignored by the device: the guard refuses to write.
	Managed bool
	// HasValue and Value are the device's own value for the setting.
	HasValue bool
	Value    string
	// Snapshot is the vendor's whole device configuration, for the backup file.
	Snapshot json.RawMessage
	// Saved is opaque to the guard; it is handed back to the transport.
	Saved map[string]json.RawMessage
}

// RadioWriter is the transport half of managed-mode AP radio writes: one
// setting of one band per operation ("channel", "power", "bandwidth",
// "disabled"; band "24", "5" or "6"; value "auto" means clear the device's
// own value). The guard owns allowlist, audit, backup, read-back and revert.
type RadioWriter interface {
	Vendor() string
	ReadRadio(ctx context.Context, band, setting string) (RadioState, error)
	// PlanRadio reports whether the device already has the value, whether the
	// write creates a device-level setting the vendor cannot remove, and an
	// error when the existing configuration is not understood.
	PlanRadio(cur RadioState, band, setting, value string) (already, createsOverride bool, err error)
	ApplyRadio(ctx context.Context, cur RadioState, band, setting, value string) error
	// RadioApplied reports whether a read-back shows exactly the change.
	RadioApplied(got, cur RadioState, band, setting, value string) bool
	// OthersChanged lists settings other than the radio that differ.
	OthersChanged(before, after RadioState) []string
	// RestoreRadio puts the setting back as in before, reads back and
	// compares. overrideLeft is true when the vendor could not remove a
	// setting the write created and a neutral value was written instead.
	RestoreRadio(ctx context.Context, before RadioState, band, setting string) (overrideLeft bool, err error)
}

// ErrAuth: the device or cloud refused the credential outright. Retrying the
// same request cannot succeed; a connector's own error matches it with
// errors.Is.
var ErrAuth = errors.New("connector: the credential was refused")

// ErrNoWriteAccess means the vendor refused the credential for a write (as
// opposed to a failed write): nothing changed, so nothing needs reverting.
var ErrNoWriteAccess = errors.New("connector: the credential cannot write")

// ErrReadBackMismatch means a change or a restore was sent but a read-back
// does not show it.
var ErrReadBackMismatch = errors.New("connector: read-back does not match")

// WLANRef identifies one Wi-Fi network.
type WLANRef struct {
	ID string
	// ForSite is false when another layer (an organisation template) serves
	// the network, so it cannot be edited at site level. SiteKnown is false
	// when the vendor did not say.
	ForSite, SiteKnown bool
}

// WLANSettingState is one setting of one Wi-Fi network as read. Value is a
// canonical string ("true", "42", "24,5"); Saved is opaque, for the restore.
type WLANSettingState struct {
	Present bool
	Value   string
	Saved   json.RawMessage
}

// WLANSpec describes a Wi-Fi network to create.
type WLANSpec struct {
	SSID     string
	Hidden   bool
	Bands    []string // "24", "5", "6"
	VLAN     int      // 0: no VLAN
	Security string   // "" or "open"; "wpa2-psk", "wpa2-wpa3-psk", "wpa3-psk" with PSK
	PSK      string   // never formatted, audited or logged
	APID     string   // the one AP the network is applied to
}

// WLANWriter is the transport half of managed-mode Wi-Fi network writes. The
// guard owns which SSIDs may be touched, ownership, audit, read-back and revert.
// Setting keys: enabled, hide_ssid, vlan_enabled, vlan_id, bands, max_num_clients.
type WLANWriter interface {
	Vendor() string
	// FindWLAN returns the one network with this SSID; an error if several share it.
	FindWLAN(ctx context.Context, ssid string) (WLANRef, bool, error)
	DuplicateSSIDs(ctx context.Context) ([]string, error)

	ReadWLANSetting(ctx context.Context, id, key string) (WLANSettingState, error)
	WLANSettingIs(st WLANSettingState, key, value string) bool
	WriteWLANSetting(ctx context.Context, id, key, value string) error
	WLANSettingApplied(ctx context.Context, id, key, value string) (bool, error)
	// RestoreWLANSetting puts the saved value back and reads back (ErrReadBackMismatch).
	RestoreWLANSetting(ctx context.Context, id, key string, saved WLANSettingState) error

	ReadWLANAuth(ctx context.Context, id string) (WLANSettingState, error)
	WLANAuthIs(st WLANSettingState, security, psk string) bool
	WriteWLANAuth(ctx context.Context, id, security, psk string) error
	WLANAuthApplied(ctx context.Context, id, security, psk string) (bool, error)
	RestoreWLANAuth(ctx context.Context, id string, saved WLANSettingState) error

	CreateWLAN(ctx context.Context, spec WLANSpec) (id string, err error)
	WLANSSID(ctx context.Context, id string) (string, error)
	DeleteWLAN(ctx context.Context, id string) error
}

// Scope is what a managed-mode writer may change on ONE switch: the port and
// VLAN allowlist the guard enforces before any vendor call. Connectors supply
// constructors that fill it from their own port naming; the policy is neutral.
type Scope struct {
	VLANMin, VLANMax int
	Reserved         map[int]bool // VLANs that are never touched (VLAN 1, management)
	// Member lists reserved VLANs a port may still be put on (owner, 2026-12-07: the
	// management VLAN is allowed on ports 2-24); they are never created or deleted.
	Member   map[int]bool
	Writable func(port string) bool
	Denied   func(port string) bool
	// Ready, when set, must return true before any port is written: a lab-owned
	// switch is held until the port facing this host has been learned.
	Ready func() bool
}

// VLANOK reports whether id may be created, deleted or put on a port.
func (sc Scope) VLANOK(id int) bool {
	return id >= sc.VLANMin && id <= sc.VLANMax && !sc.Reserved[id]
}

// PortVLANOK reports whether a port may be put on the VLAN (membership only).
func (sc Scope) PortVLANOK(id int) bool {
	return id >= sc.VLANMin && id <= sc.VLANMax && (!sc.Reserved[id] || sc.Member[id])
}

// PortOK reports whether the port may be written at all.
func (sc Scope) PortOK(p string) bool {
	return (sc.Ready == nil || sc.Ready()) && sc.Writable(p) && !sc.Denied(p)
}
