package aoscx

// System identity and uptime of the real switch. boot_time (seconds since the
// epoch), applied_hostname and software_version are documented properties of
// the System resource (AOS-CX v10.13 reference, fetched 2026-12-06). CPU and
// memory are NOT read from here: the keys inside `subsystems`
// resource_utilization are not documented, so they stay unavailable until a
// real read shows them (`probe-shape`); Mist supplies them meanwhile.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// SystemInfo is what FetchSystem returns.
type SystemInfo struct {
	Hostname string
	Version  string
	Uptime   model.Optional[int64]
}

// FetchSystem reads boot time, hostname and software version (GET only).
func (s *Session) FetchSystem(ctx context.Context, now time.Time) (SystemInfo, error) {
	b, err := s.Get(ctx, "system?attributes=boot_time,applied_hostname,software_version")
	if err != nil {
		return SystemInfo{}, err
	}
	var v struct {
		BootTime *float64 `json:"boot_time"`
		Hostname string   `json:"applied_hostname"`
		Version  string   `json:"software_version"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return SystemInfo{}, err
	}
	si := SystemInfo{Hostname: v.Hostname, Version: v.Version, Uptime: model.None[int64]()}
	if v.BootTime != nil && *v.BootTime > 0 {
		if up := now.Unix() - int64(*v.BootTime); up >= 0 {
			si.Uptime = model.Some(up)
		}
	}
	return si, nil
}

// FetchSystemMAC reads the switch's base MAC (GET only), which AOS-CX sends as
// its LLDP chassis id. It is its own request so that a firmware without the
// attribute cannot take the hostname and uptime down with it.
//
// ASSUMPTION: the attribute name `system_mac` comes from no document in
// docs/SOURCES.md and no fixture in testdata/, and has not been read from a
// real switch (`probe-shape -cx system` on one would show the real key). A
// value that is not a MAC is an error, never passed on.
func (s *Session) FetchSystemMAC(ctx context.Context) (string, error) {
	b, err := s.Get(ctx, "system?attributes=system_mac")
	if err != nil {
		return "", err
	}
	var v struct {
		MAC string `json:"system_mac"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return "", err
	}
	mac, ok := model.NormalizeMAC(v.MAC)
	if !ok {
		return "", errors.New("aoscx: the switch did not report a system MAC")
	}
	return mac, nil
}

// Apply copies the observed identity onto a snapshot.
func (si SystemInfo) Apply(snap *model.SwitchSnapshot) {
	if si.Hostname != "" {
		snap.Hostname = si.Hostname
	}
	if v, ok := si.Uptime.Get(); ok {
		snap.UptimeSec = model.Some(v)
	}
}

// FetchSerial reads the chassis serial number (GET only), used to confirm that
// a switch is the one the maintainer pinned as lab-owned before any widened write
// scope is granted. It fails closed: no readable serial, no pin match.
// FetchPartNumber reads the chassis part number (e.g. a JL or R-number SKU).
func (s *Session) FetchPartNumber(ctx context.Context) (string, error) {
	b, err := s.Get(ctx, "system/subsystems/chassis,1?attributes=product_info")
	if err != nil {
		return "", err
	}
	var v struct {
		ProductInfo struct {
			Part string `json:"part_number"`
		} `json:"product_info"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return "", err
	}
	if v.ProductInfo.Part == "" {
		return "", errors.New("aoscx: the switch did not report a part number")
	}
	return v.ProductInfo.Part, nil
}

func (s *Session) FetchSerial(ctx context.Context) (string, error) {
	b, err := s.Get(ctx, "system/subsystems/chassis,1?attributes=product_info")
	if err != nil {
		return "", err
	}
	var v struct {
		ProductInfo struct {
			Serial string `json:"serial_number"`
		} `json:"product_info"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return "", err
	}
	if v.ProductInfo.Serial == "" {
		return "", errors.New("aoscx: the switch did not report a serial number")
	}
	return v.ProductInfo.Serial, nil
}

// ErrNoPoEBudget means the chassis answered and reports no PoE power to give:
// no poe_power.available_power, or one that is not positive. It is not a failed
// read.
var ErrNoPoEBudget = errors.New("aoscx: the switch did not report its PoE power budget")

// FetchPoEBudget reads the switch's total PoE power available in watts (GET only):
// chassis poe_power.available_power (370 on the maintainer's 6300M, the test-bed record, 2026-12-07).
func (s *Session) FetchPoEBudget(ctx context.Context) (float64, error) {
	b, err := s.Get(ctx, "system/subsystems/chassis,1?attributes=poe_power")
	if err != nil {
		return 0, err
	}
	var v struct {
		PoE struct {
			Available *float64 `json:"available_power"`
		} `json:"poe_power"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return 0, err
	}
	if v.PoE.Available == nil || *v.PoE.Available <= 0 {
		return 0, ErrNoPoEBudget
	}
	return *v.PoE.Available, nil
}

// FetchUtilization reads the management module's CPU and memory use in percent (GET
// only): subsystems?depth=2 -> "management_module,*".resource_utilization {cpu, memory}
// (38 and 18 on the maintainer's 6300M, the test-bed record, 2026-12-07).
func (s *Session) FetchUtilization(ctx context.Context) (cpu, mem float64, err error) {
	b, err := s.Get(ctx, "system/subsystems?depth=2&attributes=type,state,resource_utilization")
	if err != nil {
		return 0, 0, err
	}
	var all map[string]struct {
		Type string `json:"type"`
		Util *struct {
			CPU    *float64 `json:"cpu"`
			Memory *float64 `json:"memory"`
		} `json:"resource_utilization"`
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return 0, 0, err
	}
	for name, v := range all {
		if (v.Type == "management_module" || strings.HasPrefix(name, "management_module")) && v.Util != nil && v.Util.CPU != nil && v.Util.Memory != nil {
			return *v.Util.CPU, *v.Util.Memory, nil
		}
	}
	return 0, 0, errors.New("aoscx: no management module reported its CPU and memory use")
}
