package model

import (
	"net"
	"regexp"
	"strings"
	"time"
)

// APRadio is one radio of a real access point, as observed.
type APRadio struct {
	Band          string          `json:"band"` // "2.4", "5" or "6": from the vendor's own band field, never guessed from a key name
	Channel       Optional[int]   `json:"channel"`
	WidthMHz      Optional[int]   `json:"width_mhz"`
	TxPowerDBm    Optional[int]   `json:"tx_power_dbm"`
	NoiseFloorDBm Optional[int]   `json:"noise_floor_dbm"`
	NumClients    Optional[int]   `json:"num_clients"`
	UtilAllPct    Optional[int]   `json:"util_all_pct"`
	RxBytes       Optional[int64] `json:"rx_bytes"`
	TxBytes       Optional[int64] `json:"tx_bytes"`
	// Airtime split, percent of time: own transmit, receive in our BSS, and everything
	// else heard on the channel (other BSSs, unknown/undecodable Wi-Fi, non-Wi-Fi).
	UtilTxPct     Optional[int]   `json:"util_tx_pct"`
	UtilRxPct     Optional[int]   `json:"util_rx_pct"`
	UtilInterfPct Optional[int]   `json:"util_interf_pct"`
	TxPkts        Optional[int64] `json:"tx_pkts"`
	// MAC is the radio's base MAC from Mist (radio_stat.band_*.mac), canonical form;
	// a WLAN's BSSID on this radio is this MAC plus the WLAN's slot (1..15).
	MAC string `json:"mac,omitempty"`
}

// APPort is one wired port of the real AP (Mist port_stat, e.g. "eth0").
type APPort struct {
	Name       string         `json:"name"`
	Up         Optional[bool] `json:"up"`
	SpeedMbps  Optional[int]  `json:"speed_mbps"`
	FullDuplex Optional[bool] `json:"full_duplex"`
}

// APClient is one wireless client attributed to the AP.
type APClient struct {
	MAC      string            `json:"mac"` // canonical lowercase colon form
	Band     string            `json:"band"`
	BSSID    string            `json:"bssid"`
	SSID     string            `json:"ssid"`
	Channel  Optional[int]     `json:"channel"`
	RSSI     Optional[float64] `json:"rssi_dbm"`
	RxBytes  Optional[int64]   `json:"rx_bytes"`
	TxBytes  Optional[int64]   `json:"tx_bytes"`
	LastSeen time.Time         `json:"last_seen"`
	// Hostname and IP are only populated when the operator opts in
	// (telemetry.include_real_client_names).
	Hostname string `json:"hostname,omitempty"`
	IP       string `json:"ip,omitempty"`

	// Client insight (Mist stats_wireless_client). Every field is optional:
	// unavailable is never zero.
	SNR        Optional[float64] `json:"snr_db"`
	Proto      string            `json:"proto,omitempty"` // a, b, g, n, ac, ax, be
	UptimeSec  Optional[int64]   `json:"uptime_sec"`
	IdleSec    Optional[int64]   `json:"idle_sec"`
	TxRateMbps Optional[float64] `json:"tx_rate_mbps"`
	RxRateMbps Optional[float64] `json:"rx_rate_mbps"`
	TxPkts     Optional[int64]   `json:"tx_pkts"`
	RxPkts     Optional[int64]   `json:"rx_pkts"`
	TxRetries  Optional[int64]   `json:"tx_retries"`
	RxRetries  Optional[int64]   `json:"rx_retries"`
	VLAN       Optional[int]     `json:"vlan"`
	AssocTime  time.Time         `json:"assoc_time"`
	IsGuest    Optional[bool]    `json:"is_guest"`
}

// APSnapshot is one timestamped observation of a real AP.
type APSnapshot struct {
	Source     string       `json:"source"`
	Provenance string       `json:"provenance"`
	ObservedAt time.Time    `json:"observed_at"`
	Health     SourceHealth `json:"health"`
	Name       string       `json:"name,omitempty"` // the AP's own name in the vendor cloud
	DeviceID   string       `json:"device_id,omitempty"`
	// IP is the AP's own IPv4 address as the vendor reports it now; "" when it reports none.
	IP        string            `json:"ip,omitempty"`
	CPUPct    Optional[float64] `json:"cpu_pct"`
	MemPct    Optional[float64] `json:"mem_pct"`
	Connected Optional[bool]    `json:"connected"` // does the vendor cloud see the AP as connected
	UptimeSec Optional[int64]   `json:"uptime_sec"`
	Radios    []APRadio         `json:"radios"`
	Ports     []APPort          `json:"ports"`
	Clients   []APClient        `json:"clients"`
	// WLANs are the site's enabled WLANs and the bands each is on, so a VAP can be
	// reported for an SSID that has no client yet (lab the lab-pair record: without VAP rows the
	// controller leaves every radio INIT and says the AP broadcasts nothing).
	WLANs []APWLAN `json:"wlans,omitempty"`
	// Neighbors are the other Wi-Fi networks this AP hears (Mist insights/rogues),
	// for the controller's RF Environment screen.
	Neighbors []APNeighbor `json:"neighbors,omitempty"`
	// Spectrum is the per-channel view from the scanning radio (nil: none known).
	// Attempts are recent client association attempts (newest last).
	Attempts   []APAttempt  `json:"attempts,omitempty"`
	Spectrum   []APSpectrum `json:"spectrum,omitempty"`
	SpectrumAt time.Time    `json:"spectrum_at,omitempty"` // when Spectrum was last read
	// Warnings records anything the persona cannot represent honestly (for
	// example two radios on the same band), so it is reported rather than
	// silently dropped.
	Warnings []string `json:"warnings,omitempty"`
}

// Fresh reports whether the snapshot is recent enough to render as live.
func (s APSnapshot) Fresh(now time.Time, maxAge time.Duration) bool {
	return s.Health == SourceOK && !s.ObservedAt.IsZero() && now.Sub(s.ObservedAt) <= maxAge
}

// NormalizeMAC returns the canonical lowercase colon-separated form of a MAC
// in any of the common spellings (Mist uses 12 bare hex digits). ok=false for
// anything that is not 6 bytes.
var hexMAC12 = regexp.MustCompile(`^[0-9a-f]{12}$`)

// NormalizeHexMAC turns "aa:bb:cc:dd:ee:ff" or "aabbccddeeff" into 12 lowercase
// hex characters, the spelling a station is named by in a block list. The
// all-zero and broadcast addresses are refused.
func NormalizeHexMAC(s string) (string, bool) {
	clean := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(s)))
	if !hexMAC12.MatchString(clean) || clean == "000000000000" || clean == "ffffffffffff" {
		return "", false
	}
	return clean, true
}

func NormalizeMAC(s string) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(s))
	if len(t) == 12 && !strings.ContainsAny(t, ":-.") {
		var b strings.Builder
		for i := 0; i < 12; i += 2 {
			if i > 0 {
				b.WriteByte(':')
			}
			b.WriteString(t[i : i+2])
		}
		t = b.String()
	}
	hw, err := net.ParseMAC(t)
	if err != nil || len(hw) != 6 {
		return "", false
	}
	return hw.String(), true
}

// APWLAN is one enabled WLAN and its bands ("2.4", "5", "6").
type APWLAN struct {
	SSID  string   `json:"ssid"`
	Bands []string `json:"bands"`
	// BSSIDs maps a band to the BSSID a real client was seen on for this SSID
	// and band (this tool, earlier or now). A band with no entry has no known
	// BSSID and is NOT reported as a VAP: nothing is invented.
	BSSIDs map[string]string `json:"bssids,omitempty"`
}

// APNeighbor is one other Wi-Fi network heard by the AP.
// APSpectrum is one 20 MHz channel as the AP's dedicated scanning radio sees it
// (Mist rrm/current/devices/{id}/band/{band}); 0..1 scores become percent.
type APSpectrum struct {
	Band       string // "2.4", "5" or "6"
	Channel    int
	NoiseDBm   int
	UtilPct    int // all airtime in use
	OtherPct   int // other networks
	NonWiFiPct int
	OtherSSID  string
	OtherRSSI  *int
}

type APNeighbor struct {
	BSSID    string // canonical lowercase colon form
	SSID     string
	Band     string // "2.4", "5" or "6"
	Channel  int
	WidthMHz int // 0 when unknown
	RSSIDBm  int // average signal heard, dBm
	LastSeen time.Time
}

// APAttempt is one client association attempt at the AP, correlated from the
// vendor's per-client events (the controller's WiFi -> Connectivity screen).
type APAttempt struct {
	MAC     string    `json:"mac"`
	SSID    string    `json:"ssid"`
	Band    string    `json:"band"` // "2.4", "5", "6"
	BSSID   string    `json:"bssid,omitempty"`
	Channel int       `json:"channel,omitempty"`
	At      time.Time `json:"at"`
	RSSI    float64   `json:"rssi_dbm,omitempty"`
	Success bool      `json:"success"`
	// Failure is the stage that failed: "assoc", "auth", "ip" or "dns" (empty on success).
	Failure string `json:"failure,omitempty"`
	// Latencies in milliseconds; 0 means not reported.
	AssocMs float64 `json:"assoc_ms,omitempty"`
	IPMs    float64 `json:"ip_ms,omitempty"`
	DNSMs   float64 `json:"dns_ms,omitempty"`
	// AssocAt is when the association event was seen; IPSinceAssocMs is the time from
	// association to the IP being assigned (the 4-way handshake plus DHCP).
	AssocAt        time.Time `json:"assoc_at,omitempty"`
	IPSinceAssocMs float64   `json:"ip_since_assoc_ms,omitempty"`
}
