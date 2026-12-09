package mist

import "encoding/json"

// Response types: ONLY fields documented in the Mist OpenAPI spec
// (stats_ap, ap_radio_stat, stats_ap_port_stat, stats_wireless_client) are
// declared, as pointers where the spec allows null, so absent never equals zero.

type RadioStat struct {
	Bandwidth  *int    `json:"bandwidth"` // MHz; spec enum lists 0,20,40,80,160; 320 (Wi-Fi 7, 6 GHz) is accepted by Mist per the maintainer
	Channel    *int    `json:"channel"`
	MAC        string  `json:"mac"`
	NoiseFloor *int    `json:"noise_floor"` // dBm
	NumClients *int    `json:"num_clients"`
	Power      *int    `json:"power"` // dBm
	RxBytes    *int64  `json:"rx_bytes"`
	TxBytes    *int64  `json:"tx_bytes"`
	Usage      *string `json:"usage"`    // operating band: "24", "5" or "6"
	UtilAll    *int    `json:"util_all"` // percent
	// Airtime split (percent). Seen on a real AP47 (the test-bed record, 2026-12-07): tx, rx in
	// our BSS, rx from other BSSs, unknown/undecodable Wi-Fi, non-Wi-Fi.
	UtilTx              *int   `json:"util_tx"`
	UtilRxInBSS         *int   `json:"util_rx_in_bss"`
	UtilRxOtherBSS      *int   `json:"util_rx_other_bss"`
	UtilUnknownWifi     *int   `json:"util_unknown_wifi"`
	UtilNonWifi         *int   `json:"util_non_wifi"`
	UtilUndecodableWifi *int   `json:"util_undecodable_wifi"`
	TxPkts              *int64 `json:"tx_pkts"`
}

type RadioStats struct {
	Band24 *RadioStat `json:"band_24"`
	Band5  *RadioStat `json:"band_5"`
	Band6  *RadioStat `json:"band_6"`
}

type PortStat struct {
	Up         *bool  `json:"up"`
	Speed      *int   `json:"speed"` // Mbps
	FullDuplex *bool  `json:"full_duplex"`
	RxBytes    *int64 `json:"rx_bytes"`
	TxBytes    *int64 `json:"tx_bytes"`
}

// APStat is one element of GET .../stats/devices?type=ap.
type APStat struct {
	ID         string              `json:"id"`  // the AP's device UUID (needed for the per-device RRM reads)
	MAC        string              `json:"mac"` // 12 bare hex digits in Mist
	Name       *string             `json:"name"`
	Model      *string             `json:"model"`
	IP         string              `json:"ip"`     // stats_ap.ip: the AP's current IPv4 address
	Status     *string             `json:"status"` // spec: free string; filter enum all|connected|disconnected
	Uptime     *float64            `json:"uptime"` // seconds
	LastSeen   *float64            `json:"last_seen"`
	NumClients *int                `json:"num_clients"`
	RadioStat  *RadioStats         `json:"radio_stat"`
	PortStat   map[string]PortStat `json:"port_stat"`
	CPUUtil    *float64            `json:"cpu_util"`    // percent
	MemUsedKB  *float64            `json:"mem_used_kb"` // kilobytes
	MemTotalKB *float64            `json:"mem_total_kb"`
}

// WirelessClient is one element of GET .../stats/clients (wireless variant of
// the oneOf; wired clients carry no ap_mac and are ignored).
type WirelessClient struct {
	MAC      string   `json:"mac"`
	APMAC    string   `json:"ap_mac"`
	Band     string   `json:"band"` // 24, 5, 5-dedicated, 5-selectable, 6, 6-dedicated, 6-selectable
	BSSID    string   `json:"bssid"`
	SSID     string   `json:"ssid"`
	Channel  *int     `json:"channel"`
	RSSI     *float64 `json:"rssi"` // dBm
	RxBytes  *int64   `json:"rx_bytes"`
	TxBytes  *int64   `json:"tx_bytes"`
	LastSeen *float64 `json:"last_seen"` // epoch seconds
	Hostname string   `json:"hostname"`

	// Client insight fields, all documented on stats_wireless_client in the Mist
	// OpenAPI 2610.1.0 (fetched 2026-12-06). IP is real and only copied with
	// telemetry.include_real_client_names.
	IP        string          `json:"ip"`
	SNR       *float64        `json:"snr"`
	Proto     string          `json:"proto"` // a, b, g, n, ac, ax, be
	Uptime    *float64        `json:"uptime"`
	IdleTime  *float64        `json:"idle_time"`
	TxRate    *float64        `json:"tx_rate"` // PHY rate, Mbps
	RxRate    *float64        `json:"rx_rate"`
	TxPkts    *int64          `json:"tx_pkts"`
	RxPkts    *int64          `json:"rx_pkts"`
	TxRetries *int64          `json:"tx_retries"`
	RxRetries *int64          `json:"rx_retries"`
	VLANID    json.RawMessage `json:"vlan_id"` // documented as a string; accepted as a number too
	AssocTime *float64        `json:"assoc_time"`
	IsGuest   *bool           `json:"is_guest"`
}
