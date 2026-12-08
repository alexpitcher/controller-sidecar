package mist

// Narrow, AP-scoped device and station actions on Mist (2026-12-08):
//   - POST   /api/v1/sites/{site}/devices/{ap}/locate     blink locate LED
//   - POST   /api/v1/sites/{site}/devices/{ap}/unlocate   stop locate LED
//   - POST   /api/v1/sites/{site}/clients/disconnect      deauthenticate 1..64 client MACs
//   - GET/POST/PUT/DELETE /api/v1/sites/{site}/wxtags[/{id}]
//     and /api/v1/sites/{site}/wxrules[/{id}]             maintain the single
//     AP-scoped blocklist tag ("hpen-unifi-blocked-clients") + block rule
//     (apply_to="aps", ap_ids=[ap]); never touches any other wxtag or wxrule.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// BlockedClientsTagName is the dedicated Mist WxTag this service owns for UniFi's
// blocked Wi-Fi clients. No other wxtag or wxrule is ever modified or deleted.
const BlockedClientsTagName = "hpen-unifi-blocked-clients"

var hexMAC12Re = regexp.MustCompile(`^[0-9a-f]{12}$`)

// NormalizeHexMAC turns "aa:bb:cc:dd:ee:ff" or "aabbccddeeff" into 12 lowercase hex chars.
func NormalizeHexMAC(s string) (string, bool) {
	clean := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(s)))
	if !hexMAC12Re.MatchString(clean) || clean == "000000000000" || clean == "ffffffffffff" {
		return "", false
	}
	return clean, true
}

func validHexMACSlice(list []string, minLen, maxLen int) bool {
	if len(list) < minLen || len(list) > maxLen {
		return false
	}
	for _, m := range list {
		if !hexMAC12Re.MatchString(m) {
			return false
		}
	}
	return true
}

// ValidDisconnectBody checks POST /clients/disconnect: {"macs":["aabbccddeeff",...]}.
func ValidDisconnectBody(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var v struct {
		MACs []string `json:"macs"`
	}
	if len(b) > 2048 || dec.Decode(&v) != nil || dec.More() {
		return false
	}
	return validHexMACSlice(v.MACs, 1, 64)
}

// ValidBlockedWxTagBody checks POST/PUT /wxtags for BlockedClientsTagName.
func ValidBlockedWxTagBody(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var v struct {
		Name   string   `json:"name"`
		Type   string   `json:"type"`
		Match  string   `json:"match"`
		Op     string   `json:"op"`
		Values []string `json:"values"`
	}
	if len(b) > 16384 || dec.Decode(&v) != nil || dec.More() {
		return false
	}
	return v.Name == BlockedClientsTagName && v.Type == "match" &&
		v.Match == "client_mac" && v.Op == "in" && validHexMACSlice(v.Values, 1, 512)
}

// ValidBlockedWxRuleBody checks POST/PUT /wxrules scoped strictly to apID and a registered tagID.
func (c *Client) ValidBlockedWxRuleBody(apID string, b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var v struct {
		Order     int      `json:"order"`
		Action    string   `json:"action"`
		Enabled   *bool    `json:"enabled"`
		ApplyTo   string   `json:"apply_to"`
		APIDs     []string `json:"ap_ids"`
		SrcWxTags []string `json:"src_wxtags"`
	}
	if len(b) > 2048 || dec.Decode(&v) != nil || dec.More() {
		return false
	}
	if v.Order < 1 || v.Action != "block" || v.Enabled == nil || !*v.Enabled {
		return false
	}
	if v.ApplyTo != "aps" || len(v.APIDs) != 1 || v.APIDs[0] != apID {
		return false
	}
	return len(v.SrcWxTags) == 1 && c.wxTagOK(v.SrcWxTags[0])
}

func (c *Client) allowWxTag(id string) error {
	if !wlanIDRe.MatchString(id) {
		return errors.New("mist: not a wxtag id")
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.wxTags == nil {
		c.wxTags = map[string]bool{}
	}
	c.wxTags[id] = true
	return nil
}

func (c *Client) wxTagOK(id string) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.wxTags[id]
}

func (c *Client) allowWxRule(id string) error {
	if !wlanIDRe.MatchString(id) {
		return errors.New("mist: not a wxrule id")
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.wxRules == nil {
		c.wxRules = map[string]bool{}
	}
	c.wxRules[id] = true
	return nil
}

func (c *Client) wxRuleOK(id string) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.wxRules[id]
}

func (c *Client) apActionsAllowed(site, apID string) func(*http.Request) bool {
	siteBase := "/api/v1/sites/" + url.PathEscape(site)
	locPath := siteBase + "/devices/" + url.PathEscape(apID) + "/locate"
	unlocPath := siteBase + "/devices/" + url.PathEscape(apID) + "/unlocate"
	discPath := siteBase + "/clients/disconnect"
	tagsBase := siteBase + "/wxtags"
	rulesBase := siteBase + "/wxrules"

	return func(r *http.Request) bool {
		if r.URL.RawQuery != "" || (r.Method != http.MethodDelete && r.GetBody == nil) {
			return false
		}
		p := r.URL.EscapedPath()
		var body []byte
		if r.GetBody != nil {
			if rc, err := r.GetBody(); err == nil {
				body, _ = io.ReadAll(io.LimitReader(rc, 32768))
				rc.Close()
			}
		}
		switch r.Method {
		case http.MethodPost:
			switch p {
			case locPath, unlocPath:
				t := bytes.TrimSpace(body)
				return len(t) == 0 || bytes.Equal(t, []byte("{}"))
			case discPath:
				return ValidDisconnectBody(body)
			case tagsBase:
				return ValidBlockedWxTagBody(body)
			case rulesBase:
				return c.ValidBlockedWxRuleBody(apID, body)
			}
		case http.MethodPut:
			if strings.HasPrefix(p, tagsBase+"/") {
				id := strings.TrimPrefix(p, tagsBase+"/")
				return wlanIDRe.MatchString(id) && c.wxTagOK(id) && ValidBlockedWxTagBody(body)
			}
			if strings.HasPrefix(p, rulesBase+"/") {
				id := strings.TrimPrefix(p, rulesBase+"/")
				return wlanIDRe.MatchString(id) && c.wxRuleOK(id) && c.ValidBlockedWxRuleBody(apID, body)
			}
		case http.MethodDelete:
			if strings.HasPrefix(p, tagsBase+"/") {
				id := strings.TrimPrefix(p, tagsBase+"/")
				return wlanIDRe.MatchString(id) && c.wxTagOK(id)
			}
			if strings.HasPrefix(p, rulesBase+"/") {
				id := strings.TrimPrefix(p, rulesBase+"/")
				return wlanIDRe.MatchString(id) && c.wxRuleOK(id)
			}
		}
		return false
	}
}

// LocateAP starts (locate=true) or stops (locate=false) the Mist AP's locate blink.
func (c *Client) LocateAP(ctx context.Context, deviceID string, locate bool) error {
	if !deviceIDRe.MatchString(deviceID) {
		return errors.New("mist: locate requires a valid AP device UUID")
	}
	verb := "unlocate"
	if locate {
		verb = "locate"
	}
	p := "/api/v1/sites/" + url.PathEscape(c.site) + "/devices/" + url.PathEscape(deviceID) + "/" + verb
	_, err := c.wlanCall(ctx, http.MethodPost, p, []byte("{}"))
	return err
}

// DisconnectClients asks Mist to immediately disconnect the given client MACs.
func (c *Client) DisconnectClients(ctx context.Context, macs []string) error {
	var clean []string
	seen := map[string]bool{}
	for _, m := range macs {
		h, ok := NormalizeHexMAC(m)
		if !ok {
			return fmt.Errorf("mist: invalid client MAC for disconnect")
		}
		if !seen[h] {
			seen[h] = true
			clean = append(clean, h)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	sort.Strings(clean)
	body, _ := json.Marshal(map[string]any{"macs": clean})
	p := "/api/v1/sites/" + url.PathEscape(c.site) + "/clients/disconnect"
	_, err := c.wlanCall(ctx, http.MethodPost, p, body)
	return err
}

type wxTagRecord struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	Match  string   `json:"match"`
	Op     string   `json:"op"`
	Values []string `json:"values"`
}

type wxRuleRecord struct {
	ID        string   `json:"id"`
	Order     int      `json:"order"`
	Action    string   `json:"action"`
	Enabled   bool     `json:"enabled"`
	ApplyTo   string   `json:"apply_to"`
	APIDs     []string `json:"ap_ids"`
	SrcWxTags []string `json:"src_wxtags"`
}

func (c *Client) listWxTags(ctx context.Context) ([]wxTagRecord, error) {
	var out []wxTagRecord
	err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+"/wxtags", nil, &out)
	return out, err
}

func (c *Client) listWxRules(ctx context.Context) ([]wxRuleRecord, error) {
	var out []wxRuleRecord
	err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+"/wxrules", nil, &out)
	return out, err
}

func findOurWxTag(tags []wxTagRecord) *wxTagRecord {
	for i := range tags {
		if tags[i].Name == BlockedClientsTagName {
			return &tags[i]
		}
	}
	return nil
}

func findOurWxRule(rules []wxRuleRecord, apID, tagID string) *wxRuleRecord {
	if tagID == "" {
		return nil
	}
	for i := range rules {
		r := &rules[i]
		if len(r.SrcWxTags) == 1 && r.SrcWxTags[0] == tagID &&
			r.ApplyTo == "aps" && len(r.APIDs) == 1 && r.APIDs[0] == apID {
			return r
		}
	}
	return nil
}

func sameSortedHex(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	cp := make([]string, len(got))
	for i, s := range got {
		cp[i] = strings.ToLower(s)
	}
	sort.Strings(cp)
	for i := range cp {
		if cp[i] != want[i] {
			return false
		}
	}
	return true
}

// BlockedClients reads the current set of blocked client MACs (12-char lowercase hex,
// sorted) enforced by this service's AP-scoped wxrule on apID. Read-only.
func (c *Client) BlockedClients(ctx context.Context, apID string) ([]string, error) {
	tags, err := c.listWxTags(ctx)
	if err != nil {
		return nil, err
	}
	rules, err := c.listWxRules(ctx)
	if err != nil {
		return nil, err
	}
	tag := findOurWxTag(tags)
	if tag == nil {
		return nil, nil
	}
	rule := findOurWxRule(rules, apID, tag.ID)
	if rule == nil || rule.Action != "block" || !rule.Enabled {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range tag.Values {
		if h, ok := NormalizeHexMAC(m); ok && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out, nil
}

// SyncBlockedClients reconciles Mist's AP-scoped blocked-client wxtag + wxrule
// with the desired list of blocked client MACs, verifying the final state by read-back.
// When macs is empty, any existing rule and tag created by this service are deleted.
func (c *Client) SyncBlockedClients(ctx context.Context, apID string, macs []string) (changed bool, count int, err error) {
	if !deviceIDRe.MatchString(apID) {
		return false, 0, errors.New("mist: SyncBlockedClients requires a valid AP device UUID")
	}
	seen := map[string]bool{}
	var want []string
	for _, m := range macs {
		if h, ok := NormalizeHexMAC(m); ok && !seen[h] {
			seen[h] = true
			want = append(want, h)
		}
	}
	sort.Strings(want)

	tags, err := c.listWxTags(ctx)
	if err != nil {
		return false, 0, err
	}
	rules, err := c.listWxRules(ctx)
	if err != nil {
		return false, 0, err
	}
	tag := findOurWxTag(tags)
	var tagID string
	if tag != nil {
		tagID = tag.ID
	}
	rule := findOurWxRule(rules, apID, tagID)

	siteBase := "/api/v1/sites/" + url.PathEscape(c.site)
	if len(want) == 0 {
		if rule != nil {
			if err := c.allowWxRule(rule.ID); err != nil {
				return false, 0, err
			}
			if _, err := c.wlanCall(ctx, http.MethodDelete, siteBase+"/wxrules/"+rule.ID, nil); err != nil {
				return false, 0, err
			}
			changed = true
		}
		if tag != nil {
			if err := c.allowWxTag(tag.ID); err != nil {
				return changed, 0, err
			}
			if _, err := c.wlanCall(ctx, http.MethodDelete, siteBase+"/wxtags/"+tag.ID, nil); err != nil {
				return changed, 0, err
			}
			changed = true
		}
		if changed {
			afterT, errT := c.listWxTags(ctx)
			afterR, errR := c.listWxRules(ctx)
			if errT != nil || errR != nil || findOurWxTag(afterT) != nil || findOurWxRule(afterR, apID, tagID) != nil {
				return changed, 0, errors.New("mist: blocked-client wxtag/wxrule still present after delete")
			}
		}
		return changed, 0, nil
	}

	tagMatches := tag != nil && tag.Type == "match" && tag.Match == "client_mac" && tag.Op == "in" && sameSortedHex(tag.Values, want)
	ruleMatches := rule != nil && rule.Action == "block" && rule.Enabled
	if tagMatches && ruleMatches {
		return false, len(want), nil
	}

	tagBody, _ := json.Marshal(map[string]any{
		"name":   BlockedClientsTagName,
		"type":   "match",
		"match":  "client_mac",
		"op":     "in",
		"values": want,
	})
	if tag == nil {
		b, err := c.wlanCall(ctx, http.MethodPost, siteBase+"/wxtags", tagBody)
		if err != nil {
			return false, 0, err
		}
		var created wxTagRecord
		if json.Unmarshal(b, &created) != nil || !wlanIDRe.MatchString(created.ID) {
			return false, 0, errors.New("mist: created wxtag returned no valid id")
		}
		tagID = created.ID
		changed = true
	} else {
		if err := c.allowWxTag(tag.ID); err != nil {
			return false, 0, err
		}
		if !tagMatches {
			if _, err := c.wlanCall(ctx, http.MethodPut, siteBase+"/wxtags/"+tag.ID, tagBody); err != nil {
				return false, 0, err
			}
			changed = true
		}
	}
	if err := c.allowWxTag(tagID); err != nil {
		return changed, 0, err
	}

	ruleBody, _ := json.Marshal(map[string]any{
		"order":      1,
		"action":     "block",
		"enabled":    true,
		"apply_to":   "aps",
		"ap_ids":     []string{apID},
		"src_wxtags": []string{tagID},
	})
	if rule == nil {
		b, err := c.wlanCall(ctx, http.MethodPost, siteBase+"/wxrules", ruleBody)
		if err != nil {
			return changed, 0, err
		}
		var created wxRuleRecord
		if json.Unmarshal(b, &created) != nil || !wlanIDRe.MatchString(created.ID) {
			return changed, 0, errors.New("mist: created wxrule returned no valid id")
		}
		_ = c.allowWxRule(created.ID)
		changed = true
	} else if !ruleMatches {
		if err := c.allowWxRule(rule.ID); err != nil {
			return changed, 0, err
		}
		if _, err := c.wlanCall(ctx, http.MethodPut, siteBase+"/wxrules/"+rule.ID, ruleBody); err != nil {
			return changed, 0, err
		}
		changed = true
	}

	afterT, errT := c.listWxTags(ctx)
	afterR, errR := c.listWxRules(ctx)
	if errT != nil || errR != nil {
		return changed, 0, errors.New("mist: read-back of wxtags/wxrules failed")
	}
	gotTag := findOurWxTag(afterT)
	if gotTag == nil || !sameSortedHex(gotTag.Values, want) {
		return changed, 0, errors.New("mist: wxtag read-back did not match blocked client MACs")
	}
	gotRule := findOurWxRule(afterR, apID, gotTag.ID)
	if gotRule == nil || gotRule.Action != "block" || !gotRule.Enabled {
		return changed, 0, errors.New("mist: wxrule read-back did not show an enabled AP-scoped block rule")
	}
	return changed, len(want), nil
}
