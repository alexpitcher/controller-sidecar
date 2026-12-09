package hp1910

import (
	"context"
	"fmt"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
)

// PortWriter is the HP 1910 implementation of connector.PortWriter: port name,
// admin state and PoE on or off. It reads through the SNMP reader and writes
// through the command line; policy, audit, read-back and revert are the
// guard's (internal/writeguard). Never run on a real switch.
//
// Link speed and VLAN membership are not implemented. Undoing either exactly
// needs the port's stored configuration (its link type; speed and duplex as two
// separate settings), which the standard MIBs the reader uses do not carry.
type PortWriter struct {
	R   *Reader
	CLI *CLI
}

var _ connector.PortWriter = (*PortWriter)(nil)

func (*PortWriter) Vendor() string { return "hp1910" }

// port finds a front-panel port by its native name.
func (w *PortWriter) port(ctx context.Context, name string) (portRef, Product, error) {
	w.R.mu.Lock()
	ports, product := w.R.ports, w.R.product
	w.R.mu.Unlock()
	if ports == nil {
		if _, err := w.R.Identify(ctx); err != nil {
			return portRef{}, Product{}, err
		}
		w.R.mu.Lock()
		ports, product = w.R.ports, w.R.product
		w.R.mu.Unlock()
	}
	for _, p := range ports {
		if p.spec.NativeID == name {
			return p, product, nil
		}
	}
	return portRef{}, Product{}, fmt.Errorf("hp1910: %q is not a port of this switch", name)
}

func (w *PortWriter) get(ctx context.Context, col snmpv2c.OID, idx string) (snmpv2c.Value, error) {
	oid, err := snmpv2c.ParseOID(col.String() + "." + idx)
	if err != nil {
		return snmpv2c.Value{}, err
	}
	vbs, err := w.R.C.Get(ctx, oid)
	if err != nil {
		return snmpv2c.Value{}, fmt.Errorf("hp1910: %w", err)
	}
	if vbs[0].Value.Missing() {
		return snmpv2c.Value{}, fmt.Errorf("hp1910: the switch has no %s", oid)
	}
	return vbs[0].Value, nil
}

// poeIndex is the row of POWER-ETHERNET-MIB for a port, under the reader's
// rule: only when every row's port number is the ifIndex of a port of this
// switch. Otherwise PoE cannot be read back, so it cannot be written.
func (w *PortWriter) poeIndex(ctx context.Context, ref portRef, product Product) (string, error) {
	if !product.PoE {
		return "", connector.ErrUnsupported
	}
	w.R.mu.Lock()
	ports := w.R.ports
	w.R.mu.Unlock()
	rows, err := w.R.column(ctx, oidPethAdmin)
	if err != nil {
		return "", err
	}
	known := map[string]bool{}
	for _, p := range ports {
		known[p.ifIndex] = true
	}
	found := ""
	for k := range rows {
		_, port, ok := strings.Cut(k, ".")
		if !ok || !known[port] {
			return "", connector.ErrUnsupported
		}
		if port == ref.ifIndex {
			if found != "" {
				return "", connector.ErrUnsupported
			}
			found = k
		}
	}
	if found == "" {
		return "", connector.ErrUnsupported
	}
	return found, nil
}

func (w *PortWriter) ReadPortSetting(ctx context.Context, port string, s connector.PortSetting) (string, error) {
	ref, product, err := w.port(ctx, port)
	if err != nil {
		return "", err
	}
	switch s {
	case connector.SettingDescription:
		v, err := w.get(ctx, oidIfAlias, ref.ifIndex)
		if err != nil {
			return "", err
		}
		t, ok := v.Text()
		if !ok {
			return "", fmt.Errorf("hp1910: ifAlias of %s is not text", port)
		}
		return t, nil
	case connector.SettingAdmin:
		v, err := w.get(ctx, oidIfAdminStatus, ref.ifIndex)
		if err != nil {
			return "", err
		}
		switch n, _ := v.Number(); n {
		case 1:
			return "up", nil
		case 2:
			return "down", nil
		}
		return "", fmt.Errorf("hp1910: ifAdminStatus of %s is neither up nor down", port)
	case connector.SettingPoE:
		idx, err := w.poeIndex(ctx, ref, product)
		if err != nil {
			return "", err
		}
		v, err := w.get(ctx, oidPethAdmin, idx)
		if err != nil {
			return "", err
		}
		switch n, _ := v.Number(); n {
		case 1:
			return "on", nil
		case 2:
			return "off", nil
		}
		return "", fmt.Errorf("hp1910: pethPsePortAdminEnable of %s is neither true nor false", port)
	}
	return "", fmt.Errorf("hp1910: unknown port setting %q", s)
}

func (w *PortWriter) WritePortSetting(ctx context.Context, port string, s connector.PortSetting, value string) error {
	blocked := func(format string, a ...any) error {
		return fmt.Errorf("%w: hp1910: "+format, append([]any{safety.ErrMutationBlocked}, a...)...)
	}
	ref, product, err := w.port(ctx, port)
	if err != nil {
		return blocked("%v", err)
	}
	// the uplinks are never written, whatever the caller's scope says
	if ref.spec.Kind != "access" {
		return blocked("%s is an uplink port; uplinks are never written", port)
	}
	var line string
	switch s {
	case connector.SettingDescription:
		line = "description " + value
		if value == "" {
			line = "undo description"
		}
	case connector.SettingAdmin:
		switch value {
		case "up":
			line = "undo shutdown"
		case "down":
			line = "shutdown"
		default:
			return blocked("admin state %q is neither up nor down", value)
		}
	case connector.SettingPoE:
		// no write for a setting that could not be read back
		if _, err := w.poeIndex(ctx, ref, product); err != nil {
			return err
		}
		switch value {
		case "on":
			line = "poe enable"
		case "off":
			line = "undo poe enable"
		default:
			return blocked("PoE %q is neither on nor off", value)
		}
	default:
		return blocked("unknown port setting %q", s)
	}
	return w.CLI.Configure(ctx, port, line)
}
