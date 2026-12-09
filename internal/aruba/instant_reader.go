package aruba

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// InstantReader reads one access point in Instant mode; it implements
// connector.APReader. The text it parses is what the "Aruba Instant 8.x CLI
// Reference Guide" prints for each command:
//
//   - show aps: one row per AP of the cluster with its Type (the model),
//     Name, Zone and, per radio, "radioN Channel", "radioN Power (dBm)",
//     "radioN Utilization (%)" and "radioN Noise Floor (dBm)".
//   - show stats ap <ip>: "2.4 GHz Channel:<ch>" and "5.0 GHz Channel:<ch>",
//     which is the AP's own statement of which band a channel is on, and a
//     Usage table whose newest row has "CPU Utilization (%)".
//   - show clients: one row per client (MAC Address, ESSID, Access Point,
//     Channel, Type, Signal).
//   - show network: one row per Wi-Fi network (ESSID, Band, Status, Zone, Active).
//   - show version: "AP uptime is ...".
//
// show aps prints no band for a radio. A radio's band is therefore taken from
// show stats ap by matching its channel; a radio whose channel that command
// does not name is left out and reported in Warnings, never guessed.
type InstantReader struct {
	Client *InstantClient
	// APIP is the address of the AP to report, as show aps lists it. In a
	// cluster the client talks to the conductor and names the member here.
	APIP string
	// Names copies client names and addresses into the snapshot
	// (telemetry.include_real_client_names).
	Names  bool
	Source string // "aruba-instant-live" when empty
	Now    func() time.Time

	mu       sync.Mutex
	closed   bool
	debugCmd string // which spelling of the client debug command this AP accepts; "-" = neither
}

func (r *InstantReader) Vendor() string { return "aruba-instant" }

func (r *InstantReader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// apRow finds this AP's row in show aps. The address may carry a trailing "*"
// (the guide's own example prints one; it is not explained there and is ignored).
func (r *InstantReader) apRow(ctx context.Context) (table, []string, error) {
	text, err := r.Client.Show(ctx, r.APIP, "show aps")
	if err != nil {
		return table{}, nil, err
	}
	for _, t := range parseTables(text) {
		if t.col("IP Address", false) < 0 || t.col("Type", false) < 0 {
			continue
		}
		for _, row := range t.Rows {
			if strings.TrimSuffix(t.get(row, "IP Address"), "*") == r.APIP {
				return t, row, nil
			}
		}
	}
	return table{}, nil, fmt.Errorf("aruba-instant: show aps lists no access point with the address given as ap_ip")
}

var bandLabel = regexp.MustCompile(`^(2\.4|5|5\.0|6|6\.0) ?GHz Channel$`)

// bandChannels reads "<band> GHz Channel:<channel>" from show stats ap:
// channel text -> band.
func bandChannels(text string) map[string]string {
	out := map[string]string{}
	for k, v := range keyValues(text) {
		m := bandLabel.FindStringSubmatch(k)
		if m == nil || v == "" {
			continue
		}
		out[v] = strings.TrimSuffix(m[1], ".0")
	}
	return out
}

type instantRadio struct {
	model.APRadio
	channelText string
}

func instantRadios(t table, row []string, bands map[string]string) (radios []instantRadio, warnings []string) {
	seen := map[string]bool{}
	for n := 0; n < 3; n++ {
		p := "radio" + strconv.Itoa(n) + " "
		chText := t.get(row, p+"Channel")
		ch, width, ok := ParseChannel(chText)
		if !ok {
			continue // "-": the radio is off, or the AP has no such radio
		}
		band, known := bands[chText]
		if !known {
			warnings = append(warnings, fmt.Sprintf("radio%d is on channel %s but show stats ap names no band for that channel; the radio is not reported", n, chText))
			continue
		}
		if seen[band] {
			warnings = append(warnings, fmt.Sprintf("radio%d is a second radio on the %s GHz band; only the first is reported", n, band))
			continue
		}
		seen[band] = true
		rd := model.APRadio{Band: band, Channel: model.Some(ch), WidthMHz: model.Some(width)}
		if v, ok := leadingInt(t.getPrefix(row, p+"Power")); ok {
			rd.TxPowerDBm = model.Some(v)
		}
		if v, ok := leadingInt(t.getPrefix(row, p+"Utilization")); ok {
			rd.UtilAllPct = model.Some(v)
		}
		if v, ok := leadingInt(t.getPrefix(row, p+"Noise Floor")); ok {
			rd.NoiseFloorDBm = model.Some(v)
		}
		radios = append(radios, instantRadio{APRadio: rd, channelText: chText})
	}
	return radios, warnings
}

// Identify reads the AP's model and the bands its radios are on.
func (r *InstantReader) Identify(ctx context.Context) (connector.APIdentity, error) {
	if err := ctx.Err(); err != nil {
		return connector.APIdentity{}, err
	}
	t, row, err := r.apRow(ctx)
	if err != nil {
		return connector.APIdentity{}, err
	}
	m := modelName(t.get(row, "Type"))
	if m == "" {
		return connector.APIdentity{}, errors.New("aruba-instant: the AP reports no type")
	}
	id := connector.APIdentity{Model: m}
	stats, err := r.Client.Show(ctx, r.APIP, "show stats ap "+r.APIP)
	if err != nil {
		return connector.APIdentity{}, err
	}
	radios, _ := instantRadios(t, row, bandChannels(stats))
	for _, rd := range radios {
		id.Bands = append(id.Bands, rd.Band)
	}
	return id, nil
}

// clientProto maps the Type column of show clients to an 802.11 generation.
// The guide describes the column only as "the type of the Wi-Fi client"; the
// values it prints in examples are "AN" and "GN". The mapping of the letters
// to 802.11a/g/n/ac/ax is the IEEE naming, not a documented table: unknown
// values are left empty.
func clientProto(t string) string {
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case "A":
		return "a"
	case "G":
		return "g"
	case "AN", "GN":
		return "n"
	case "AC":
		return "ac"
	case "AX":
		return "ax"
	}
	return ""
}

var uptimeRE = regexp.MustCompile(`AP uptime is (?:(\d+) weeks? )?(?:(\d+) days? )?(?:(\d+) hours? )?(?:(\d+) minutes? )?(?:(\d+) seconds?)?`)

func parseInstantUptime(text string) (int64, bool) {
	m := uptimeRE.FindStringSubmatch(text)
	if m == nil || strings.TrimSpace(m[0]) == "AP uptime is" {
		return 0, false
	}
	var total int64
	for i, unit := range []int64{7 * 86400, 86400, 3600, 60, 1} {
		if m[i+1] != "" {
			n, _ := strconv.ParseInt(m[i+1], 10, 64)
			total += n * unit
		}
	}
	return total, true
}

// clientBSSIDs reads the BSSID each client is on from the client debug table.
// The REST guide lists the command as "show client debug" and the CLI
// reference as "show clients debug"; whichever this AP accepts is remembered.
// An AP that accepts neither yields no BSSIDs and one warning.
func (r *InstantReader) clientBSSIDs(ctx context.Context) (map[string]string, string, error) {
	r.mu.Lock()
	known := r.debugCmd
	r.mu.Unlock()
	tries := []string{"show client debug", "show clients debug"}
	if known == "-" {
		return nil, "the AP accepts neither \"show client debug\" nor \"show clients debug\", so no BSSID is known and no Wi-Fi network is reported as broadcast", nil
	}
	if known != "" {
		tries = []string{known}
	}
	for _, cmd := range tries {
		text, err := r.Client.Show(ctx, r.APIP, cmd)
		if errors.Is(err, ErrInstantParse) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		r.mu.Lock()
		r.debugCmd = cmd
		r.mu.Unlock()
		out := map[string]string{}
		for _, t := range parseTables(text) {
			if t.col("MAC Address", false) < 0 || t.col("BSSID", false) < 0 {
				continue
			}
			for _, row := range t.Rows {
				mac, ok1 := model.NormalizeMAC(t.get(row, "MAC Address"))
				bss, ok2 := model.NormalizeMAC(t.get(row, "BSSID"))
				if ok1 && ok2 {
					out[mac] = bss
				}
			}
		}
		return out, "", nil
	}
	r.mu.Lock()
	r.debugCmd = "-"
	r.mu.Unlock()
	return r.clientBSSIDs(ctx)
}

// Fetch reads the AP's radios, clients and Wi-Fi networks.
func (r *InstantReader) Fetch(ctx context.Context) (model.APSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.APSnapshot{}, err
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return model.APSnapshot{}, errors.New("aruba-instant: reader closed")
	}
	t, row, err := r.apRow(ctx)
	if err != nil {
		return model.APSnapshot{}, err
	}
	stats, err := r.Client.Show(ctx, r.APIP, "show stats ap "+r.APIP)
	if err != nil {
		return model.APSnapshot{}, err
	}
	clientsText, err := r.Client.Show(ctx, r.APIP, "show clients")
	if err != nil {
		return model.APSnapshot{}, err
	}
	netText, err := r.Client.Show(ctx, r.APIP, "show network")
	if err != nil {
		return model.APSnapshot{}, err
	}
	verText, err := r.Client.Show(ctx, r.APIP, "show version")
	if err != nil {
		return model.APSnapshot{}, err
	}
	bssids, bssWarn, err := r.clientBSSIDs(ctx)
	if err != nil {
		return model.APSnapshot{}, err
	}

	src := r.Source
	if src == "" {
		src = "aruba-instant-live"
	}
	now := r.now()
	snap := model.APSnapshot{
		Source: src, Provenance: "Aruba Instant REST monitoring API (show commands)", ObservedAt: now, Health: model.SourceOK,
		Name: t.get(row, "Name"),
		// show aps lists the active APs of the cluster, and this one answered
		Connected: model.Some(true),
	}
	if bssWarn != "" {
		snap.Warnings = append(snap.Warnings, bssWarn)
	}
	if up, ok := parseInstantUptime(verText); ok {
		snap.UptimeSec = model.Some(up)
	}
	for _, st := range parseTables(stats) {
		// the Usage table; its first row is the newest sample
		if i := st.col("CPU Utilization (%)", false); i >= 0 && len(st.Rows) > 0 && st.col("Timestamp", false) == 0 {
			if v, ok := leadingInt(st.Rows[0][i]); ok {
				snap.CPUPct = model.Some(float64(v))
			}
			break
		}
	}

	radios, warns := instantRadios(t, row, bandChannels(stats))
	snap.Warnings = append(snap.Warnings, warns...)
	bandOfChannel := map[int]string{}
	for _, rd := range radios {
		ch, _ := rd.Channel.Get()
		bandOfChannel[ch] = rd.Band
	}

	// clients of this AP: the Access Point column holds the AP's name (the
	// guide's example) or its address (the guide's column description)
	apName := t.get(row, "Name")
	perBand := map[string]int{}
	strays := 0
	type seenBSS struct{ ssid, band string }
	bssOf := map[seenBSS]string{}
	for _, ct := range parseTables(clientsText) {
		if ct.col("MAC Address", false) < 0 || ct.col("Access Point", false) < 0 {
			continue
		}
		for _, crow := range ct.Rows {
			mac, ok := model.NormalizeMAC(ct.get(crow, "MAC Address"))
			if !ok {
				continue
			}
			if on := ct.get(crow, "Access Point"); on != apName && on != r.APIP {
				continue
			}
			ch, _, ok := ParseChannel(ct.get(crow, "Channel"))
			band, onRadio := bandOfChannel[ch]
			if !ok || !onRadio {
				strays++
				continue
			}
			ssid := ct.get(crow, "ESSID")
			if ssid == "" {
				ssid = ct.get(crow, "Network") // the column's name in show stats output
			}
			c := model.APClient{MAC: mac, Band: band, SSID: ssid, Channel: model.Some(ch), LastSeen: now,
				BSSID: bssids[mac], Proto: clientProto(ct.get(crow, "Type"))}
			// Signal is in dB (show stats client labels the same figure
			// "Signal (dB)"): a signal-to-noise ratio, not dBm, so it is
			// reported as SNR and RSSI stays unavailable.
			if v, ok := leadingInt(ct.get(crow, "Signal")); ok && v > 0 {
				c.SNR = model.Some(float64(v))
			}
			if r.Names {
				c.Hostname, c.IP = ct.get(crow, "Name"), ct.get(crow, "IP Address")
			}
			if c.BSSID != "" {
				bssOf[seenBSS{ssid, band}] = c.BSSID
			}
			perBand[band]++
			snap.Clients = append(snap.Clients, c)
		}
	}
	if strays > 0 {
		snap.Warnings = append(snap.Warnings, fmt.Sprintf("%d client(s) listed for this AP are on a channel none of its reported radios is on; they are not reported", strays))
	}
	for _, rd := range radios {
		rd.NumClients = model.Some(perBand[rd.Band])
		snap.Radios = append(snap.Radios, rd.APRadio)
	}

	// Wi-Fi networks: enabled, active, and in this AP's zone ("-" = every AP)
	zone := t.get(row, "Zone")
	for _, nt := range parseTables(netText) {
		if nt.col("ESSID", false) < 0 || nt.col("Band", false) < 0 || nt.col("Status", false) < 0 {
			continue
		}
		for _, nrow := range nt.Rows {
			ssid := nt.get(nrow, "ESSID")
			if ssid == "" || nt.get(nrow, "Status") != "Enabled" {
				continue
			}
			if a := nt.get(nrow, "Active"); a != "" && a != "Yes" {
				continue
			}
			if z := nt.get(nrow, "Zone"); z != "" && z != "-" && z != zone {
				continue
			}
			var want []string
			switch b := nt.get(nrow, "Band"); b {
			case "all":
				for _, rd := range radios {
					want = append(want, rd.Band)
				}
			case "2.4", "5", "6":
				want = []string{b}
			case "5.0", "6.0":
				want = []string{strings.TrimSuffix(b, ".0")}
			default:
				snap.Warnings = append(snap.Warnings, fmt.Sprintf("a Wi-Fi network has band %q, which is not understood; it is not reported", b))
				continue
			}
			w := model.APWLAN{SSID: ssid}
			for _, b := range want {
				if _, has := perBandRadio(radios, b); !has {
					continue
				}
				w.Bands = append(w.Bands, b)
				if bss := bssOf[seenBSS{ssid, b}]; bss != "" {
					if w.BSSIDs == nil {
						w.BSSIDs = map[string]string{}
					}
					w.BSSIDs[b] = bss
				}
			}
			if len(w.Bands) > 0 {
				snap.WLANs = append(snap.WLANs, w)
			}
		}
	}
	return snap, nil
}

func perBandRadio(radios []instantRadio, band string) (instantRadio, bool) {
	for _, rd := range radios {
		if rd.Band == band {
			return rd, true
		}
	}
	return instantRadio{}, false
}

// Close logs out of the AP. Safe to call twice.
func (r *InstantReader) Close(ctx context.Context) error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return r.Client.Close(ctx)
}

var _ connector.APReader = (*InstantReader)(nil)
