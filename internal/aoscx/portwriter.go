package aoscx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// PortWriter is the AOS-CX transport for connector.PortWriter. It carries the
// vendor facts only (REST paths, the user_config.admin quirk, PoE
// admin_disable); the policy and verification are in internal/writeguard.
type PortWriter struct{ S *Session }

// NewPortWriter wraps a session that was opened with AllowWrites.
func NewPortWriter(s *Session) *PortWriter { return &PortWriter{S: s} }

var _ connector.PortWriter = (*PortWriter)(nil)

func (*PortWriter) Vendor() string { return "aoscx" }

func ifacePath(port string) string { return "system/interfaces/" + url.PathEscape(port) }

func (p *PortWriter) ReadPortSetting(ctx context.Context, port string, s connector.PortSetting) (string, error) {
	switch s {
	case connector.SettingPoE:
		b, err := p.S.Get(ctx, ifacePath(port)+"/poe_interface")
		if err != nil {
			return "", err
		}
		var v struct {
			Config struct {
				AdminDisable *bool `json:"admin_disable"`
			} `json:"config"`
		}
		if err := json.Unmarshal(b, &v); err != nil || v.Config.AdminDisable == nil {
			return "", errors.New("writeguard: PoE state (config.admin_disable) not present in the switch's reply")
		}
		if *v.Config.AdminDisable {
			return "off", nil
		}
		return "on", nil
	case connector.SettingAdmin, connector.SettingDescription:
		b, err := p.S.Get(ctx, ifacePath(port))
		if err != nil {
			return "", err
		}
		var v struct {
			Admin       *string `json:"admin"`
			Description *string `json:"description"`
			UserConfig  struct {
				Admin *string `json:"admin"`
			} `json:"user_config"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return "", errors.New("writeguard: unreadable interface reply")
		}
		if s == connector.SettingAdmin {
			// Real FL.10.18.1002: user_config.admin is the configured state and
			// the one that decides link behaviour; the top-level admin can be
			// "up" while user_config.admin is "down". A port configured from
			// the CLI with "no shutdown" has neither key (null), which is up.
			switch {
			case v.UserConfig.Admin != nil:
				return *v.UserConfig.Admin, nil
			case v.Admin != nil:
				return *v.Admin, nil
			}
			return "up", nil
		}
		if v.Description == nil {
			return "", nil // absent means empty
		}
		return *v.Description, nil
	}
	return "", fmt.Errorf("%w: %q", connector.ErrUnsupported, s)
}

func (p *PortWriter) WritePortSetting(ctx context.Context, port string, s connector.PortSetting, value string) error {
	var body []byte
	path := ifacePath(port)
	switch s {
	case connector.SettingAdmin:
		// Both keys: PATCHing only the top-level admin returns 204 but leaves
		// user_config.admin untouched on real firmware (lab evidence, S1).
		body, _ = json.Marshal(map[string]any{"admin": value, "user_config": map[string]any{"admin": value}})
	case connector.SettingDescription:
		body, _ = json.Marshal(map[string]any{"description": value})
	case connector.SettingPoE:
		body, _ = json.Marshal(map[string]any{"config": map[string]any{"admin_disable": value == "off"}})
		path += "/poe_interface"
	default:
		return fmt.Errorf("%w: %q", connector.ErrUnsupported, s)
	}
	return p.S.Patch(ctx, path, body)
}
