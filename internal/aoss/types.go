package aoss

// The resources this package reads, with only the fields it uses. Where each
// name comes from (docs/SOURCES.md 29-31):
//
//	A = Aruba's sample code, aruba/arubaos-switch-api-python (API v4) and
//	    aruba/aos-switch-ansible-collection;
//	R = responses recorded from a 2930M on WC.16.10 (API v6) that ship as test
//	    data in napalm-automation-community/napalm-arubaos-switch. A third
//	    party's recording of a different model: it shows the shape, it is not
//	    evidence about a 2530.
//
// Nothing here has been observed on a 2530 by this project. Every field is a
// pointer or tolerates absence, so a field the switch does not send stays
// unavailable instead of becoming zero.

import "encoding/json"

// systemStatus is GET system/status (A: firmware_version; R: the rest).
type systemStatus struct {
	Name            string `json:"name"`
	FirmwareVersion string `json:"firmware_version"`
	ProductModel    string `json:"product_model"`
	// BaseMAC is the chassis address, written as two groups of six hex digits (R).
	BaseMAC struct {
		Octets string `json:"octets"`
	} `json:"base_ethernet_address"`
}

// transceiver is GET transceivers/<serial> (A: port_id, type, serial_number).
type transceiver struct {
	PortID string `json:"port_id"`
	Type   string `json:"type"`
}

// transceiverDiag is GET transceivers/<serial>/diagnostics (A; the key
// "diagnoistic_support_type" is spelled as Aruba's sample reads it).
type transceiverDiag struct {
	Support string `json:"diagnoistic_support_type"`
	DOM     *struct {
		TempC  *float64 `json:"temperature_in_degree_celsius"`
		Volts  *float64 `json:"voltage_in_volts"`
		BiasMA *float64 `json:"tx_bias_in_milliampere"`
		TxDBm  *float64 `json:"tx_power_in_dbm"`
		RxDBm  *float64 `json:"rx_power_in_dbm"`
	} `json:"dom_diagnostics"`
}

// switchStatus is GET system/status/switch (R).
type switchStatus struct {
	SwitchType     string `json:"switch_type"`
	ProductNumber  string `json:"product_number"`
	IsPoESupported *bool  `json:"is_poe_supported"`
	Blades         []struct {
		// ProductNumber is the line card's own part number on a modular chassis (R).
		ProductNumber string `json:"product_number"`
		// IsPoESupported is given per line card on a chassis (seen on a 5406R zl2), not at the top level.
		IsPoESupported *bool      `json:"is_poe_supported"`
		DataPorts      []dataPort `json:"data_ports"`
	} `json:"blades"`
}

// dataPort is one physical port of system/status/switch (R). Values seen in
// the recording: type PT_RJ45 and PT_GBIC, sub_type "100/1000T", oper_mode
// OM_1000_FDX, poe_status POES_SEARCHING.
type dataPort struct {
	PortName   string `json:"port_name"`
	Type       string `json:"type"`
	SubType    string `json:"sub_type"`
	OperMode   string `json:"oper_mode"`
	PoEStatus  string `json:"poe_status"`
	IsInternal bool   `json:"is_internal"`
}

// portsReply is GET ports (A: port_element, id, name, is_port_up; R: the rest).
type portsReply struct {
	Ports []portElement `json:"port_element"`
}

type portElement struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Enabled    *bool  `json:"is_port_enabled"`
	Up         *bool  `json:"is_port_up"`
	ConfigMode string `json:"config_mode"`
	TrunkGroup string `json:"trunk_group"`
	LACPStatus string `json:"lacp_status"`
}

// statsReply is GET port-statistics (A: the element name, id, bytes_*,
// packets_*, error_*; R: throughput_*_bps, drop_tx, port_speed_mbps).
type statsReply struct {
	Stats []portStats `json:"port_statistics_element"`
}

type portStats struct {
	ID        string   `json:"id"`
	PacketsTx *int64   `json:"packets_tx"`
	PacketsRx *int64   `json:"packets_rx"`
	BytesTx   *int64   `json:"bytes_tx"`
	BytesRx   *int64   `json:"bytes_rx"`
	BpsTx     *float64 `json:"throughput_tx_bps"`
	BpsRx     *float64 `json:"throughput_rx_bps"`
	ErrorTx   *int64   `json:"error_tx"`
	ErrorRx   *int64   `json:"error_rx"`
	DropTx    *int64   `json:"drop_tx"`
	SpeedMbps *int64   `json:"port_speed_mbps"`
}

// poeStats is GET ports/<id>/poe/stats (A).
type poeStats struct {
	ActualWatts *float64 `json:"actual_power_in_watts"`
	// DrawnWatts is the finer figure a 5406R zl2 (KB.16.11) gives beside the
	// whole-watt one (6.7 against 6; the console said 6.7-6.8 W).
	DrawnWatts *float64 `json:"actual_power_drawn_in_watts"`
	// PowerClass is the powered device's class (seen: 4 for an AP on a 5406R).
	PowerClass *int     `json:"power_class"`
	Volts      *float64 `json:"port_voltage_in_volts"`
}

// macTableReply is GET mac-table (A: the element name, mac_address, port_id;
// R: vlan_id, and the address written as two groups of six hex digits).
type macTableReply struct {
	Entries []struct {
		MAC    string `json:"mac_address"`
		PortID string `json:"port_id"`
		VLAN   int    `json:"vlan_id"`
	} `json:"mac_table_entry_element"`
}

// lldpReply is GET lldp/remote-device (A: the path, the element name,
// local_port, system_name, system_description, port_description,
// remote_management_address; R: chassis_type, chassis_id, port_id).
// remote_management_address is one object in A and a list in R. port_type and
// the two capability objects (keys repeater, bridge, wlan_access_point, router,
// telephone, cable_device, station_only) are from R.
type lldpReply struct {
	Devices []struct {
		LocalPort       string          `json:"local_port"`
		ChassisType     string          `json:"chassis_type"`
		ChassisID       string          `json:"chassis_id"`
		PortID          string          `json:"port_id"`
		PortDescription string          `json:"port_description"`
		SystemName      string          `json:"system_name"`
		SystemDesc      json.RawMessage `json:"system_description"`
		MgmtAddress     json.RawMessage `json:"remote_management_address"`
		PortType        string          `json:"port_type"`
		CapsSupported   map[string]bool `json:"capabilities_supported"`
		CapsEnabled     map[string]bool `json:"capabilities_enabled"`
	} `json:"lldp_remote_device_element"`
}
