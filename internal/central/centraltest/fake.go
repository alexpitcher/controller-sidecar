// Package centraltest is a fake of HPE Aruba Networking Central's REST API,
// in both generations (Classic Central and new Central), for tests.
//
// BUILT FROM DOCUMENTATION: every path, parameter, field name and example
// value here comes from HPE's public API reference (docs/SOURCES.md 59 to 65),
// read on 2026-12-11. Nothing was recorded from a Central account, because no
// request has been sent to one. A test that passes against this fake proves
// the connector agrees with HPE's documents, not with Central.
//
// Every identifier is synthetic (documentation address ranges, locally
// administered MACs).
package centraltest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fake's credentials and identifiers. The secrets are distinctive so a
// test can search every output for them.
const (
	ClientID    = "synthetic-client-id-7f3a"
	ClientCred  = "SYNTH-CLIENT-SECRET-9c41d7"
	SeedRefresh = "SYNTH-REFRESH-SEED-51ab03"

	APSerial     = "CNSYNTHAP01"
	APName       = "synthetic-central-ap"
	APIP         = "192.0.2.61"
	APModel      = "AP-635"
	OtherSerial  = "CNSYNTHAP02"
	SwitchSerial = "SGSYNTHSW01"
	SwitchName   = "synthetic-central-sw"
	SwitchMAC    = "02:00:00:5c:00:01"
	NeighborName = "synthetic-neighbour"

	SSID      = "synthetic-net"
	GuestSSID = "synthetic-guest"
	Client24  = "02:00:00:c1:00:24"
	Client5   = "02:00:00:c1:00:05"
	Client6   = "02:00:00:c1:00:06"
	ClientIP  = "192.0.2.124"
	HostName  = "synthetic-laptop"
	Radio24   = "02:00:00:a0:00:10"
	Radio5    = "02:00:00:a0:00:20"
	Radio6    = "02:00:00:a0:00:30"
	BSSID24   = "02:00:00:a0:00:11"
	BSSID5    = "02:00:00:a0:00:21"
	BSSID6    = "02:00:00:a0:00:31"

	// DeviceScopeID is the AP's own scope in the configuration hierarchy;
	// SiteScopeID is its site's.
	DeviceScopeID = "1296571332"
	SiteScopeID   = "24833497"
)

// Request is one request the fake received.
type Request struct {
	Method, Path string
	Query        url.Values
	Body         string
	Auth         string
}

// Profile is one configuration profile held by the fake (new Central).
type Profile struct {
	Kind, Name string // "radios", "ap-system", "wlan-ssids"
	Local      bool
	ScopeID    string // of a local profile
	Function   string
	Body       map[string]any
}

// Fake is one Central account. Its exported fields may be changed by a test
// before or between requests (hold no lock: tests are sequential).
type Fake struct {
	API string // "new" or "classic"
	Srv *httptest.Server
	// Dir is an empty directory that lives as long as the test that made the
	// fake: where a test keeps this account's token state file.
	Dir string

	mu       sync.Mutex
	access   map[string]bool
	refresh  string
	issued   int
	requests []Request
	streams  []*StreamConn
	queue    map[string][][]byte
	// Pings counts the pings the fake received on its streams;
	// ClientDataFrames the data frames (the connector must never send one).
	Pings, ClientDataFrames int

	// Fail maps a path fragment to an HTTP status the fake answers with.
	Fail map[string]int
	// RetryAfter is the Retry-After header of a reply from Fail (seconds or an HTTP date).
	RetryAfter string
	// RefuseClient makes the token endpoint refuse the client credentials.
	RefuseClient bool
	// TokenLife is the expires_in of issued tokens, seconds (7199 when zero).
	TokenLife int
	// RemainingDay is the Classic X-RateLimit-Remaining-Day; it counts down.
	RemainingDay int
	// BrokenTokenReply makes the token endpoint answer 200 with text that is
	// not JSON and that quotes the secrets it was sent.
	BrokenTokenReply bool
	// ExtraClients adds that many more wireless clients on the 5 GHz radio.
	ExtraClients int

	// New Central data, in HPE's field names.
	AP         map[string]any
	Radios     []map[string]any
	BSSIDs     []map[string]any
	Clients    []map[string]any
	Switch     map[string]any
	Interfaces []map[string]any
	PoE        []map[string]any
	Inventory  []map[string]any
	Profiles   []*Profile
	// RefuseDeviceScope makes the fake refuse a local profile at device scope
	// (HPE does not say Central accepts one; docs/37).
	RefuseDeviceScope bool

	// Classic Central data.
	ClassicAP        map[string]any
	ClassicBSSIDs    map[string]any
	ClassicClients   []map[string]any
	ClassicSwitch    map[string]any
	ClassicPorts     []map[string]any
	ClassicPoE       []map[string]any
	ClassicNeighbors []map[string]any
}

// New starts a fake of the given generation ("new" or "classic").
func New(t testing.TB, api string) *Fake {
	t.Helper()
	f := &Fake{API: api, access: map[string]bool{}, refresh: SeedRefresh, Fail: map[string]int{}, RemainingDay: 4000, Dir: t.TempDir()}
	f.fill()
	f.Srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Srv.Close)
	return f
}

// URL is the fake's base URL; TokenURL is its GreenLake token endpoint.
func (f *Fake) URL() string      { return f.Srv.URL }
func (f *Fake) TokenURL() string { return f.Srv.URL + "/as/token.oauth2" }

// Requests returns what the fake has received so far.
func (f *Fake) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.requests...)
}

// Count counts received requests whose path contains frag.
func (f *Fake) Count(frag string) int {
	n := 0
	for _, r := range f.Requests() {
		if strings.Contains(r.Path, frag) {
			n++
		}
	}
	return n
}

// Writes returns the requests that were not GET and not a token request.
func (f *Fake) Writes() []Request {
	var out []Request
	for _, r := range f.Requests() {
		if r.Method != http.MethodGet && !strings.Contains(r.Path, "token") {
			out = append(out, r)
		}
	}
	return out
}

// ExpireTokens makes the fake forget every access token it issued, as if they
// had expired or been revoked: the next call is answered 401.
func (f *Fake) ExpireTokens() {
	f.mu.Lock()
	f.access = map[string]bool{}
	f.mu.Unlock()
}

// CurrentRefresh is the one refresh token the fake accepts now (Classic).
func (f *Fake) CurrentRefresh() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refresh
}

// TokensIssued counts successful token requests.
func (f *Fake) TokensIssued() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issued
}

func (f *Fake) fill() {
	// ---- new Central: getAccessPointDetailsV1, getAccessPointRadioListV1 ----
	f.AP = map[string]any{
		"serialNumber": APSerial, "macAddress": "02:00:00:a0:00:01", "siteId": SiteScopeID, "deviceName": APName,
		"ipv4": APIP, "model": APModel, "firmwareVersion": "10.7.0.0_90000", "status": "ONLINE",
		"uptimeInMillis": 1702794777, "deployment": "Standalone", "bandSelection": "Tri band",
		// OBSERVED SHAPE (2026-12-11, docs/11): apStats and a radio's radioStats
		// are lists of objects, a radio's power and bandwidth carry a unit, and a
		// port's speed is a bare whole number. HPE's reference says otherwise.
		"apStats": []map[string]any{{"cpuUtilization": 25.5, "memoryUtilization": 45.2, "clientCount": 3}},
		"radios": []map[string]any{
			{"macAddress": Radio24, "band": "2.4 GHz", "status": "UP", "radioNumber": 1, "bandwidth": "20 MHz", "channel": "6", "power": "9 dBm",
				"radioStats": []map[string]any{{"channelUtilization": "41", "noiseFloor": "-92"}}},
			{"macAddress": Radio5, "band": "5 GHz", "status": "UP", "radioNumber": 0, "bandwidth": "80 MHz", "channel": "36E", "power": "15 dBm",
				"radioStats": []map[string]any{{"channelUtilization": "17", "noiseFloor": "-96"}}},
			{"macAddress": Radio6, "band": "6 GHz", "status": "UP", "radioNumber": 2, "bandwidth": "160 MHz", "channel": "37S", "power": "18 dBm",
				"radioStats": []map[string]any{{"channelUtilization": "2", "noiseFloor": "-97"}}},
		},
		"ports": []map[string]any{
			{"macAddress": "02:00:00:a0:00:01", "name": "eth0", "portIndex": 0, "status": "UP", "speed": "2500", "duplex": "Full", "connector": "RJ45", "isUplink": true},
			{"macAddress": "02:00:00:a0:00:02", "name": "eth1", "portIndex": 1, "status": "DOWN", "speed": "-", "duplex": "Auto", "connector": "RJ45", "isUplink": false},
		},
		"wlans": []map[string]any{
			{"wlanName": SSID, "securityLevel": "Enterprise", "band": "2.4 GHz, 5 GHz, 6 GHz", "status": "ENABLED", "vlan": "20", "id": "wlans/" + SSID},
			{"wlanName": GuestSSID, "securityLevel": "Open", "band": "5 GHz", "status": "ENABLED", "vlan": "30", "id": "wlans/" + GuestSSID},
			{"wlanName": "synthetic-off", "securityLevel": "Personal", "band": "2.4 GHz", "status": "DISABLED", "vlan": "1"},
		},
		"id": APSerial, "type": "network-monitoring/access-point-monitoring",
	}
	f.Radios = []map[string]any{
		{"macAddress": Radio24, "status": "UP", "band": "2.4 GHz", "channel": "6", "bandwidth": "20 MHz", "mode": "Client Access", "radioNumber": 1, "power": "9",
			"channelUtilization": "41", "nonWifiInterference": "3", "txUtilization": "5", "rxUtilization": "12", "noiseFloor": "-92", "clientCount": 1, "id": APSerial + "/radios/1"},
		{"macAddress": Radio5, "status": "UP", "band": "5 GHz", "channel": "36E", "bandwidth": "80 MHz", "mode": "Client Access", "radioNumber": 0, "power": "15",
			"channelUtilization": "17", "nonWifiInterference": "0", "txUtilization": "4", "rxUtilization": "6", "noiseFloor": "-96", "clientCount": 1, "id": APSerial + "/radios/0"},
		{"macAddress": Radio6, "status": "UP", "band": "6 GHz", "channel": "37", "bandwidth": "160 MHz", "mode": "Client Access", "radioNumber": 2, "power": "18",
			"channelUtilization": "2", "nonWifiInterference": "0", "txUtilization": "1", "rxUtilization": "1", "noiseFloor": "-97", "clientCount": 1, "id": APSerial + "/radios/2"},
	}
	bss := func(serial, radio, mac, wlan string) map[string]any {
		return map[string]any{"serialNumber": serial, "deviceName": APName, "radioMacAddress": radio, "bssid": mac, "wlanName": wlan, "siteId": SiteScopeID, "id": serial + "/bssids/" + mac}
	}
	f.BSSIDs = []map[string]any{
		bss(APSerial, Radio24, BSSID24, SSID), bss(APSerial, Radio5, BSSID5, SSID), bss(APSerial, Radio6, BSSID6, SSID),
		bss(APSerial, Radio5, "02:00:00:a0:00:22", GuestSSID),
		bss(OtherSerial, "02:00:00:a0:01:20", "02:00:00:a0:01:21", "synthetic-elsewhere"),
	}
	cl := func(mac, serial, wlan, band, ch, bssid, radio string, snr int) map[string]any {
		return map[string]any{"clientName": HostName, "status": "Connected", "connectedDeviceType": "AP", "clientConnectionType": "Wireless",
			"macAddress": mac, "ipv4": ClientIP, "connectedDeviceSerial": serial, "connectedTo": APName, "lastSeenAt": nil, "wlanName": wlan,
			"vlanId": "20", "connectedAt": time.Now().Add(-42 * time.Minute).UTC().Format(time.RFC3339), "userName": "synthetic-user", "hostName": HostName,
			"wirelessBand": band, "wirelessChannel": ch, "bssid": bssid, "radioMacAddress": radio, "snr": snr, "phyType": "802.11ax",
			"type": "network-monitoring/client-monitoring", "id": mac}
	}
	f.Clients = []map[string]any{
		cl(Client24, APSerial, SSID, "2.4GHZ", "6", BSSID24, Radio24, 31),
		cl(Client5, APSerial, SSID, "5GHZ", "36", BSSID5, Radio5, 42),
		cl(Client6, APSerial, SSID, "6GHZ", "37", BSSID6, Radio6, 38),
		cl("02:00:00:c1:01:05", OtherSerial, "synthetic-elsewhere", "5GHZ", "44", "02:00:00:a0:01:21", "02:00:00:a0:01:20", 20),
	}
	f.Inventory = []map[string]any{
		{"serialNumber": APSerial, "deviceName": APName, "deviceType": "ACCESS_POINT", "model": APModel, "deviceFunction": "CAMPUS_AP", "status": "ONLINE",
			"scopeId": DeviceScopeID, "siteId": SiteScopeID, "deviceGroupId": "8100143262", "deviceGroupName": "synthetic-group"},
	}
	// an inherited (library) radio profile, an AP system profile and a network that is not ours
	f.Profiles = []*Profile{
		{Kind: "radios", Name: "default", Body: map[string]any{"name": "default", "device": []any{}}},
		{Kind: "ap-system", Name: "default", Body: map[string]any{"name": "default", "led": true}},
		{Kind: "wlan-ssids", Name: SSID, Body: map[string]any{"ssid": SSID, "essid": map[string]any{"name": SSID}, "enable": true, "opmode": "WPA3_ENTERPRISE_CCM_128"}},
	}

	// ---- new Central: getSwitchV1, listInterfacesV1, getSwitchInterfacePoeV1 ----
	f.Switch = map[string]any{"id": SwitchSerial, "serialNumber": SwitchSerial, "switchType": "cx", "ipv4": "192.0.2.62", "status": "Online",
		"macAddress": SwitchMAC, "model": "6300", "jNumber": "JL665A", "uptimeInMillis": 902794777, "deviceName": SwitchName, "siteId": SiteScopeID,
		"switchTrends": map[string]any{"cpuUtilization": 20, "memoryUtilization": 35, "poeAvailable": 370, "poeConsumption": 12}}
	port := func(n int, name, conn, oper string, speed int) map[string]any {
		return map[string]any{"id": name, "name": name, "index": n, "status": oper, "description": "", "adminStatus": "Up", "operStatus": oper, "speed": speed,
			"connector": conn, "duplex": "Full", "lag": "-", "vlanMode": "Access", "allowedVlanIds": []int{}, "nativeVlan": 1, "type": "Ethernet", "serialNumber": SwitchSerial}
	}
	f.Interfaces = []map[string]any{
		port(1, "1/1/1", "RJ45", "Up", 1000), port(2, "1/1/2", "RJ45", "Down", 0), port(3, "1/1/3", "RJ45", "Up", 100), port(4, "1/1/4", "RJ45", "Down", 0),
		port(5, "1/1/25", "SFP+", "Up", 10000), port(6, "1/1/26", "SFP+", "Down", 0),
		{"id": "lag1", "name": "lag1", "index": 100, "operStatus": "Up", "adminStatus": "Up", "connector": "-", "type": "LAG"},
		{"id": "vlan1", "name": "vlan1", "index": 200, "operStatus": "Up", "adminStatus": "Up", "connector": "", "type": "VLAN"},
	}
	f.Interfaces[0]["description"] = "synthetic-desk"
	f.Interfaces[0]["poeClass"] = "Class4"
	f.Interfaces[2]["vlanMode"] = "Trunk"
	f.Interfaces[2]["allowedVlanIds"] = []int{10, 20}
	f.Interfaces[4]["lag"] = "lag1"
	f.Interfaces[4]["transceiverProductNumber"] = "J9150D"
	f.Interfaces[4]["transceiverSerial"] = "SYNTHXCVR01"
	f.PoE = []map[string]any{{"id": "1/1/1", "name": "1/1/1", "serialNumber": SwitchSerial, "powerDrawnInWatts": 5.5, "powerDeniedCount": 0}}

	// ---- Classic Central: /monitoring/v1/aps/{serial}, /monitoring/v2/bssids, /monitoring/v1/clients/wireless ----
	f.ClassicAP = map[string]any{"serial": APSerial, "name": APName, "macaddr": "02:00:00:a0:00:01", "group_name": "synthetic-group", "status": "Up",
		"ip_address": APIP, "model": APModel, "firmware_version": "10.7.0.0_90000", "cpu_utilization": 56, "uptime": 3600, "mem_total": 80, "mem_free": 20,
		"radios": []map[string]any{
			{"macaddr": Radio5, "index": 0, "status": "Up", "channel": "149E", "band": 1, "tx_power": 15, "noise_floor": 96, "utilization": 17, "radio_type": "802.11ax", "radio_name": "Radio 5 GHz"},
			{"macaddr": Radio24, "index": 1, "status": "Up", "channel": "6", "band": 0, "tx_power": 9, "noise_floor": 92, "utilization": 41, "radio_type": "802.11ax", "radio_name": "Radio 2.4 GHz"},
			{"macaddr": Radio6, "index": 2, "status": "Up", "channel": "37S", "band": 3, "tx_power": 18, "noise_floor": 97, "utilization": 2, "radio_type": "802.11ax", "radio_name": "Radio 6 GHz"},
		},
		"ethernets": []map[string]any{
			{"macaddr": "02:00:00:a0:00:01", "index": 0, "name": "eth0", "admin_state": "Up", "operational_state": "Up", "type": "wired", "link_speed": "2500", "duplex_mode": "Full"},
			{"macaddr": "02:00:00:a0:00:02", "index": 1, "name": "eth1", "admin_state": "Up", "operational_state": "Down", "type": "wired", "link_speed": "Auto", "duplex_mode": "Auto"},
		},
		"client_count": 3, "ssid_count": 2, "site_name": "synthetic-site"}
	f.ClassicBSSIDs = map[string]any{"count": 1, "aps": []map[string]any{{"serial": APSerial, "name": APName, "macaddr": "02:00:00:a0:00:01",
		"radio_bssids": []map[string]any{
			{"index": 0, "macaddr": Radio5, "bssids": []map[string]any{{"essid": SSID, "macaddr": BSSID5}, {"essid": GuestSSID, "macaddr": "02:00:00:a0:00:22"}}},
			{"index": 1, "macaddr": Radio24, "bssids": []map[string]any{{"essid": SSID, "macaddr": BSSID24}}},
			{"index": 2, "macaddr": Radio6, "bssids": []map[string]any{{"essid": SSID, "macaddr": BSSID6}}},
		}}}}
	ccl := func(mac, radio string, sig int) map[string]any {
		return map[string]any{"macaddr": mac, "name": HostName, "ip_address": ClientIP, "username": "synthetic-user", "os_type": "Linux", "connection": "802.11AX",
			"associated_device": APSerial, "signal_strength": 4, "signal_db": sig, "snr": 40, "speed": 866, "usage": 29063323, "group_name": "synthetic-group",
			"network": SSID, "radio_mac": radio, "vlan": 20, "associated_device_name": APName}
	}
	f.ClassicClients = []map[string]any{ccl(Client24, Radio24, -61), ccl(Client5, Radio5, -52), ccl(Client6, Radio6, 65)}

	// ---- Classic Central switch ----
	f.ClassicSwitch = map[string]any{"serial": SwitchSerial, "name": SwitchName, "macaddr": SwitchMAC, "model": "6300M 24SR5 CL6 PoE 4SFP56 Swch (JL665A)",
		"group_name": "synthetic-group", "status": "Up", "ip_address": "192.0.2.62", "uptime": 418814421, "cpu_utilization": 19, "mem_total": 1000, "mem_free": 650,
		"switch_type": "ArubaCX"}
	cport := func(n, oper, speed, phy string, poe bool) map[string]any {
		return map[string]any{"port_number": n, "status": oper, "type": "Ethernet", "mode": "Auto", "tx_usage": 232, "rx_usage": 234, "has_poe": poe,
			"oper_state": oper, "admin_state": "Up", "speed": speed, "allowed_vlan": []any{}, "native_vlan": 1, "vlan_mode": "Access", "internal": "External",
			"phy_type": phy, "sub_type": phy, "duplex_mode": "Full", "is_uplink": false, "port": n}
	}
	f.ClassicPorts = []map[string]any{
		cport("1/1/1", "Up", "1000", "100/1000T", true), cport("1/1/2", "Down", "0", "100/1000T", true),
		cport("1/1/25", "Up", "10000", "SFP+SR", false),
		{"port_number": "mgmt", "type": "Ethernet", "internal": "Internal", "oper_state": "Up", "admin_state": "Up"},
	}
	f.ClassicPorts[2]["allowed_vlan"] = []any{10, 20}
	f.ClassicPoE = []map[string]any{{"port": "1/1/1", "power_drawn_in_watts": 5.5, "reserved_power_in_watts": 15.4, "port_voltage_in_volts": 54.1,
		"amperage_drawn_in_milliamps": 102, "power_class": 4, "has_poe": true}}
	f.ClassicNeighbors = []map[string]any{{"chassis_id": "02:00:00:5c:00:99", "chassis_id_type": 4, "ip": "192.0.2.70", "name": NeighborName,
		"port": "1/1/25", "remote_port": "1/1/49", "remote_port_number": "49", "sc_str": []string{"bridge", "router"}, "ec_str": []string{"bridge"}}}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.requests = append(f.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: string(body), Auth: r.Header.Get("Authorization")})
	f.mu.Unlock()

	// ---- token endpoints ----
	if r.URL.Path == "/as/token.oauth2" && f.API == "new" {
		form, _ := url.ParseQuery(string(body))
		f.token(w, r, form.Get("client_id"), form.Get("client_secret"), form.Get("grant_type") == "client_credentials", string(body), false)
		return
	}
	if r.URL.Path == "/oauth2/token" && f.API == "classic" {
		q := r.URL.Query()
		f.mu.Lock()
		good := q.Get("refresh_token") == f.refresh
		f.mu.Unlock()
		f.token(w, r, q.Get("client_id"), q.Get("client_secret"), q.Get("grant_type") == "refresh_token" && good, r.URL.RawQuery, true)
		return
	}

	for frag, code := range f.Fail {
		if strings.Contains(r.URL.Path, frag) {
			if f.RetryAfter != "" {
				w.Header().Set("Retry-After", f.RetryAfter)
			}
			// a failing reply that quotes the request, as a real API might
			writeJSON(w, code, map[string]any{"message": "failed", "echo": r.URL.String() + " " + r.Header.Get("Authorization")})
			return
		}
	}
	f.mu.Lock()
	ok := f.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if f.API == "classic" {
		f.RemainingDay--
		w.Header().Set("X-RateLimit-Limit-Day", "5000")
		w.Header().Set("X-RateLimit-Remaining-Day", strconv.Itoa(f.RemainingDay))
		w.Header().Set("X-RateLimit-Limit-Second", "7")
		w.Header().Set("X-RateLimit-Remaining-Second", "6")
	}
	f.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token", "error_description": "The access token provided is invalid"})
		return
	}
	if f.API == "new" && (r.URL.Path == StreamAP || r.URL.Path == StreamClients || r.URL.Path == StreamSwitch) {
		f.serveStream(w, r)
		return
	}
	if f.API == "new" {
		f.serveNew(w, r, body)
		return
	}
	f.serveClassic(w, r)
}

func (f *Fake) token(w http.ResponseWriter, r *http.Request, id, secret string, grantOK bool, sent string, rotate bool) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if f.BrokenTokenReply {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "<html>gateway error while handling %s</html>", sent)
		return
	}
	if f.RefuseClient || id != ClientID || secret != ClientCred || !grantOK {
		// the error quotes what was sent, as an OAuth server may
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "error_description": "refused: " + sent})
		return
	}
	f.mu.Lock()
	f.issued++
	tok := fmt.Sprintf("SYNTH-ACCESS-TOKEN-%04d", f.issued)
	f.access[tok] = true
	reply := map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": 7199}
	if f.TokenLife > 0 {
		reply["expires_in"] = f.TokenLife
	}
	if rotate {
		f.refresh = fmt.Sprintf("SYNTH-REFRESH-TOKEN-%04d", f.issued)
		reply["refresh_token"] = f.refresh
		reply["token_type"] = "bearer"
	}
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, reply)
}

// page cuts a list by limit and a numeric cursor, and returns the next cursor
// ("" at the end).
func page[T any](items []T, limit, start int) ([]T, string) {
	if limit <= 0 {
		limit = 20
	}
	if start > len(items) {
		start = len(items)
	}
	end := start + limit
	if end >= len(items) {
		return items[start:], ""
	}
	return items[start:end], strconv.Itoa(end)
}

func (f *Fake) newClients() []map[string]any {
	out := append([]map[string]any(nil), f.Clients...)
	for i := 0; i < f.ExtraClients; i++ {
		mac := fmt.Sprintf("02:00:00:c2:%02x:%02x", i/256, i%256)
		out = append(out, map[string]any{"status": "Connected", "clientConnectionType": "Wireless", "macAddress": mac, "connectedDeviceSerial": APSerial,
			"wlanName": SSID, "wirelessBand": "5GHZ", "wirelessChannel": "36", "bssid": BSSID5, "radioMacAddress": Radio5, "snr": 30, "phyType": "802.11ax"})
	}
	return out
}

func (f *Fake) serveNew(w http.ResponseWriter, r *http.Request, body []byte) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	next, _ := strconv.Atoi(q.Get("next"))
	list := func(items []map[string]any) {
		if items == nil {
			items = []map[string]any{}
		}
		got, cursor := page(items, limit, next)
		var n any
		if cursor != "" {
			n = cursor
		}
		writeJSON(w, 200, map[string]any{"items": got, "count": len(got), "total": len(items), "next": n})
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/network-config/v1alpha1/") {
		f.serveConfig(w, r, body)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	switch {
	case p == "/network-monitoring/v1/aps/"+APSerial:
		writeJSON(w, 200, f.AP)
	case p == "/network-monitoring/v1/aps/"+APSerial+"/radios":
		list(f.Radios)
	case p == "/network-monitoring/v1/bssids":
		// the documented filter: serialNumber eq '<serial>'
		var out []map[string]any
		want := ""
		if m := strings.SplitN(q.Get("filter"), "'", 3); len(m) == 3 && strings.HasPrefix(q.Get("filter"), "serialNumber eq ") {
			want = m[1]
		}
		for _, b := range f.BSSIDs {
			if want == "" || b["serialNumber"] == want {
				out = append(out, b)
			}
		}
		list(out)
	case p == "/network-monitoring/v1/clients":
		var out []map[string]any
		for _, c := range f.newClients() {
			if s := q.Get("serial-number"); s != "" && c["connectedDeviceSerial"] != s {
				continue
			}
			out = append(out, c)
		}
		list(out)
	case p == "/network-monitoring/v1/device-inventory":
		list(f.Inventory)
	case p == "/network-monitoring/v1/switches/"+SwitchSerial:
		writeJSON(w, 200, f.Switch)
	case p == "/network-monitoring/v1/switches/"+SwitchSerial+"/interfaces":
		off, _ := strconv.Atoi(q.Get("offset"))
		got, cursor := page(f.Interfaces, limit, off)
		var n any
		if cursor != "" {
			n = cursor
		}
		writeJSON(w, 200, map[string]any{"items": got, "count": len(got), "total": len(f.Interfaces), "offset": n})
	case p == "/network-monitoring/v1/switches/"+SwitchSerial+"/interface-poe":
		writeJSON(w, 200, map[string]any{"items": f.PoE, "count": len(f.PoE), "total": len(f.PoE), "offset": nil})
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found", "httpStatusCode": 404})
	}
}

// FindProfile returns the fake's profile of a kind and name at a scope
// ("" = library), or nil.
func (f *Fake) FindProfile(kind, name, scope string) *Profile {
	for _, p := range f.Profiles {
		if p.Kind == kind && p.Name == name && ((scope == "" && !p.Local) || (p.Local && p.ScopeID == scope)) {
			return p
		}
	}
	return nil
}

// serveConfig is the profile API of new Central as HPE documents it
// (docs/SOURCES.md 64, 65): GET, POST and DELETE of
// /network-config/v1alpha1/{kind}/{name}, local when object-type=LOCAL with a
// scope-id and a device-function, library otherwise.
func (f *Fake) serveConfig(w http.ResponseWriter, r *http.Request, body []byte) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/network-config/v1alpha1/"), "/")
	q := r.URL.Query()
	kind := parts[0]
	if kind != "radios" && kind != "ap-system" && kind != "wlan-ssids" {
		writeJSON(w, 404, map[string]any{"message": "Not Found"})
		return
	}
	scope := ""
	local := q.Get("object-type") == "LOCAL" || q.Get("view-type") == "LOCAL"
	if local {
		scope = q.Get("scope-id")
		if scope == "" {
			writeJSON(w, 400, map[string]any{"message": "scope-id is mandatory for LOCAL"})
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(parts) == 1 { // the list of a kind at a scope
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var out []any
		for _, p := range f.Profiles {
			if p.Kind == kind && ((!local && !p.Local) || (local && p.Local && p.ScopeID == scope)) {
				out = append(out, p.Body)
			}
		}
		key := map[string]string{"radios": "profile", "ap-system": "profile", "wlan-ssids": "wlan-ssid"}[kind]
		if out == nil {
			out = []any{}
		}
		writeJSON(w, 200, map[string]any{key: out})
		return
	}
	name := parts[1]
	cur := f.FindProfile(kind, name, scope)
	switch r.Method {
	case http.MethodGet:
		if cur == nil {
			writeJSON(w, 404, map[string]any{"message": "Not Found", "errorCode": "ERR_404"})
			return
		}
		writeJSON(w, 200, cur.Body)
	case http.MethodPost:
		if local && f.RefuseDeviceScope {
			writeJSON(w, 400, map[string]any{"message": "profile is not supported at this scope"})
			return
		}
		if cur != nil {
			writeJSON(w, 400, map[string]any{"message": "already exists"})
			return
		}
		var b map[string]any
		if json.Unmarshal(body, &b) != nil {
			writeJSON(w, 400, map[string]any{"message": "bad body"})
			return
		}
		f.Profiles = append(f.Profiles, &Profile{Kind: kind, Name: name, Local: local, ScopeID: scope, Function: q.Get("device-function"), Body: b})
		writeJSON(w, 200, map[string]any{"errorCode": "SUCC_001", "httpStatusCode": 200, "message": "Success."})
	case http.MethodDelete:
		if cur == nil {
			writeJSON(w, 404, map[string]any{"message": "Not Found"})
			return
		}
		kept := f.Profiles[:0]
		for _, p := range f.Profiles {
			if p != cur {
				kept = append(kept, p)
			}
		}
		f.Profiles = kept
		writeJSON(w, 200, map[string]any{"errorCode": "SUCC_001", "httpStatusCode": 200, "message": "Success."})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *Fake) serveClassic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	p := r.URL.Path
	switch {
	case p == "/monitoring/v1/aps/"+APSerial:
		writeJSON(w, 200, f.ClassicAP)
	case p == "/monitoring/v2/bssids":
		if q.Get("serial") != APSerial {
			writeJSON(w, 200, map[string]any{"count": 0, "aps": []any{}})
			return
		}
		writeJSON(w, 200, f.ClassicBSSIDs)
	case p == "/monitoring/v1/clients/wireless":
		all := append([]map[string]any(nil), f.ClassicClients...)
		for i := 0; i < f.ExtraClients; i++ {
			all = append(all, map[string]any{"macaddr": fmt.Sprintf("02:00:00:c2:%02x:%02x", i/256, i%256), "associated_device": APSerial,
				"network": SSID, "radio_mac": Radio5, "signal_db": -60, "snr": 30, "vlan": 20, "connection": "802.11AX"})
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 {
			limit = 100
		}
		off, _ := strconv.Atoi(q.Get("offset"))
		got, _ := page(all, limit, off)
		writeJSON(w, 200, map[string]any{"count": len(got), "clients": got})
	case p == "/monitoring/v1/switches/"+SwitchSerial:
		writeJSON(w, 200, f.ClassicSwitch)
	case p == "/monitoring/v1/cx_switches/"+SwitchSerial+"/ports", p == "/monitoring/v1/switches/"+SwitchSerial+"/ports":
		writeJSON(w, 200, map[string]any{"count": len(f.ClassicPorts), "ports": f.ClassicPorts})
	case p == "/monitoring/v1/cx_switches/"+SwitchSerial+"/poe_details":
		writeJSON(w, 200, map[string]any{"data": map[string]any{"count": len(f.ClassicPoE), "poe_details": f.ClassicPoE}})
	case p == "/monitoring/v1/cx_switches/"+SwitchSerial+"/neighbors":
		writeJSON(w, 200, map[string]any{"data": f.ClassicNeighbors})
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"description": "not found", "error_code": "0001"})
	}
}
