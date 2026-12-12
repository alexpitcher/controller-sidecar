package aruba

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// AOS8Reader reads one controller-managed access point through its ArubaOS 8
// mobility controller; it implements connector.APReader. Every command names
// the AP (ap-name), so only that AP's rows are asked for. Column names and
// value formats are the ArubaOS 8 CLI reference's:
//
//   - show ap active ap-name <n>: "AP Type" (the model number) and "Uptime"
//     ("2d:11h:5m:44s").
//   - show ap bss-table ap-name <n>: one row per BSS with "bss" (the BSSID),
//     "ess" (the SSID), "ch/EIRP/max-EIRP" ("36/10/20", "52E/18.0/23.0"),
//     "cur-cl" (clients) and the band: "band/ht-mode/bandwidth"
//     ("5GHz/VHT/80MHz") from ArubaOS 8.9, "phy" ("a-VHT", "g-HT") before it.
//   - show ap association ap-name <n>: one row per client with "mac", "bssid",
//     "essid", "vlan-id", "phy", "assoc. time" ("7m:51s") and "Flags" (an "A"
//     means currently associated).
//
// Radios are built from the BSS table: a radio that broadcasts nothing has no
// row there and is not reported. The reference gives no per-client signal in
// these commands, so client signal is unavailable.
type AOS8Reader struct {
	Client *AOS8Client
	APName string
	Source string // "aruba-aos8-live" when empty
	Now    func() time.Time

	mu     sync.Mutex
	closed bool
}

func (r *AOS8Reader) Vendor() string { return "aruba-aos8" }

func (r *AOS8Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// apNameOK refuses a name that could change the meaning of the show command
// it is placed in.
var apNameOK = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.:\-]{0,63}$`)

func (r *AOS8Reader) cmd(show string) (string, error) {
	if !apNameOK.MatchString(r.APName) {
		return "", errors.New("aruba-aos8: ap_name must be the AP's name on the controller (letters, digits, space, _ . : -)")
	}
	n := r.APName
	if strings.Contains(n, " ") {
		n = `"` + n + `"`
	}
	return show + " ap-name " + n, nil
}

func (r *AOS8Reader) show(ctx context.Context, show string) ([]map[string]string, error) {
	c, err := r.cmd(show)
	if err != nil {
		return nil, err
	}
	return r.Client.Show(ctx, c)
}

// aos8Band reads a band from the BSS table: "5GHz/VHT/80MHz" (8.9 and later),
// or the 802.11 PHY letter of "a-VHT" / "g-HT" (802.11a is 5 GHz, 802.11b and
// g are 2.4 GHz). widthMHz is 0 when the cell does not carry it.
func aos8Band(cell string) (band string, widthMHz int) {
	cell = strings.TrimSpace(cell)
	parts := strings.Split(cell, "/")
	switch {
	case strings.HasPrefix(cell, "2.4GHz"):
		band = "2.4"
	case strings.HasPrefix(cell, "5GHz"):
		band = "5"
	case strings.HasPrefix(cell, "6GHz"):
		band = "6"
	case cell == "a" || strings.HasPrefix(cell, "a-"):
		band = "5"
	case cell == "g" || cell == "b" || strings.HasPrefix(cell, "g-") || strings.HasPrefix(cell, "b-"):
		band = "2.4"
	}
	if len(parts) == 3 && strings.HasSuffix(parts[2], "MHz") {
		widthMHz, _ = strconv.Atoi(strings.TrimSuffix(parts[2], "MHz"))
	}
	return band, widthMHz
}

type aos8BSS struct {
	bssid, ssid, band string
	channel, width    int
	eirp              int
	hasEIRP           bool
	clients           int
	hasClients        bool
}

func (r *AOS8Reader) bssTable(ctx context.Context) ([]aos8BSS, []string, error) {
	rows, err := r.show(ctx, "show ap bss-table")
	if err != nil {
		return nil, nil, err
	}
	var out []aos8BSS
	var warns []string
	for _, row := range rows {
		bssid, ok := model.NormalizeMAC(row["bss"])
		if !ok {
			continue
		}
		if t := row["type"]; t != "" && t != "ap" {
			continue // an air monitor or spectrum BSS serves no clients
		}
		cell := row["band/ht-mode/bandwidth"]
		if cell == "" {
			cell = row["phy"]
		}
		band, width := aos8Band(cell)
		chParts := strings.Split(row["ch/EIRP/max-EIRP"], "/")
		ch, chWidth, chOK := ParseChannel(chParts[0])
		if band == "" || !chOK {
			warns = append(warns, "a BSS of this AP has a band or channel that is not understood; it is not reported")
			continue
		}
		if width == 0 {
			width = chWidth
		}
		b := aos8BSS{bssid: bssid, ssid: row["ess"], band: band, channel: ch, width: width}
		if len(chParts) >= 2 {
			b.eirp, b.hasEIRP = leadingInt(chParts[1])
		}
		if n, err := strconv.Atoi(row["cur-cl"]); err == nil {
			b.clients, b.hasClients = n, true
		}
		out = append(out, b)
	}
	return out, warns, nil
}

// apRow finds the AP on the controller: its row of the active table, or, when
// the controller knows the AP but does not list it as active (it is down,
// upgrading its image, or inactive for want of a group or licence), its row of
// show ap database. Seen on a Mobility Controller 8.13.3.2 (docs/11,
// 2026-12-11): a joining AP was in the database with "AP Type", "Status" and
// "Flags" while the active table was still empty. The database command takes
// no AP name, so the row is picked out of the reply by name.
func (r *AOS8Reader) apRow(ctx context.Context) (row map[string]string, active bool, err error) {
	rows, err := r.show(ctx, "show ap active")
	if err != nil {
		return nil, false, err
	}
	for _, row := range rows {
		if row["Name"] == r.APName {
			return row, true, nil
		}
	}
	if _, err := r.cmd(""); err != nil {
		return nil, false, err
	}
	rows, err = r.Client.Show(ctx, "show ap database")
	if err != nil {
		return nil, false, err
	}
	for _, row := range rows {
		if row["Name"] == r.APName {
			return row, false, nil
		}
	}
	return nil, false, errors.New("aruba-aos8: the controller lists no access point, active or not, with the name given as ap_name")
}

// Identify reads the AP's model and the bands it broadcasts on.
func (r *AOS8Reader) Identify(ctx context.Context) (connector.APIdentity, error) {
	if err := ctx.Err(); err != nil {
		return connector.APIdentity{}, err
	}
	ap, active, err := r.apRow(ctx)
	if err != nil {
		return connector.APIdentity{}, err
	}
	m := modelName(ap["AP Type"])
	if m == "" {
		return connector.APIdentity{}, errors.New("aruba-aos8: the controller reports no type for the AP")
	}
	if !active {
		return connector.APIdentity{Model: m}, nil // no radio is up, so no band is known
	}
	bss, _, err := r.bssTable(ctx)
	if err != nil {
		return connector.APIdentity{}, err
	}
	id := connector.APIdentity{Model: m}
	seen := map[string]bool{}
	for _, b := range bss {
		if !seen[b.band] {
			seen[b.band] = true
			id.Bands = append(id.Bands, b.band)
		}
	}
	sort.Strings(id.Bands)
	return id, nil
}

var durPart = regexp.MustCompile(`(\d+)([dhms])`)

// parseAOS8Duration reads "2d:11h:5m:44s" or "7m:51s" as seconds.
func parseAOS8Duration(s string) (int64, bool) {
	ms := durPart.FindAllStringSubmatch(s, -1)
	if len(ms) == 0 {
		return 0, false
	}
	var total int64
	for _, m := range ms {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		total += n * map[string]int64{"d": 86400, "h": 3600, "m": 60, "s": 1}[m[2]]
	}
	return total, true
}

// aos8Proto reads the 802.11 generation from a client's phy ("a-VHT-80sgi-3ss",
// "g-HT-20", "5GHz-HE-80-2ss"): HT is 802.11n, VHT 802.11ac, HE 802.11ax (the
// reference's own PHY legend), otherwise the bare a / g / b.
func aos8Proto(phy string) string {
	for _, p := range strings.Split(phy, "-") {
		switch p {
		case "HE":
			return "ax"
		case "VHT":
			return "ac"
		case "HT":
			return "n"
		}
	}
	switch first, _, _ := strings.Cut(phy, "-"); first {
	case "a", "b", "g":
		return first
	}
	return ""
}

// Fetch reads the AP's radios, clients and Wi-Fi networks from the controller.
func (r *AOS8Reader) Fetch(ctx context.Context) (model.APSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.APSnapshot{}, err
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return model.APSnapshot{}, errors.New("aruba-aos8: reader closed")
	}
	ap, active, err := r.apRow(ctx)
	if err != nil {
		return model.APSnapshot{}, err
	}
	if !active {
		src := r.Source
		if src == "" {
			src = "aruba-aos8-live"
		}
		// Known to the controller but not active: no radio, network or client
		// is reported, and none is made up. The database Status is "Up" with
		// the uptime in the same cell ("Up 7m:13s") for an AP that is up and
		// inactive (no network configured for it, observed 2026-12-11), and
		// "Down" or "Upgrading" otherwise.
		status := strings.TrimSpace(ap["Status"])
		up := status == "Up" || strings.HasPrefix(status, "Up ")
		snap := model.APSnapshot{
			Source: src, Provenance: "ArubaOS 8 controller API (showcommand)", ObservedAt: r.now(), Health: model.SourceOK,
			Name: r.APName, Connected: model.Some(up),
			Warnings: []string{fmt.Sprintf("the controller knows the AP but does not list it as active (status %q, flags %q); no radio is reported", status, ap["Flags"])},
		}
		if d, ok := parseAOS8Duration(strings.TrimPrefix(status, "Up")); up && ok {
			snap.UptimeSec = model.Some(d)
		}
		return snap, nil
	}
	bss, warns, err := r.bssTable(ctx)
	if err != nil {
		return model.APSnapshot{}, err
	}
	assoc, err := r.show(ctx, "show ap association")
	if err != nil {
		return model.APSnapshot{}, err
	}

	src := r.Source
	if src == "" {
		src = "aruba-aos8-live"
	}
	now := r.now()
	snap := model.APSnapshot{
		Source: src, Provenance: "ArubaOS 8 controller API (showcommand)", ObservedAt: now, Health: model.SourceOK,
		Name: r.APName, Warnings: warns,
		// the controller lists the AP as active
		Connected: model.Some(true),
	}
	if up, ok := parseAOS8Duration(ap["Uptime"]); ok {
		snap.UptimeSec = model.Some(up)
	}

	// one radio per band: its channel, power and the clients of all its BSSs
	type radio struct {
		model.APRadio
		clients    int
		hasClients bool
	}
	radios := map[string]*radio{}
	var order []string
	wlans := map[string]*model.APWLAN{}
	var wlanOrder []string
	byBSSID := map[string]aos8BSS{}
	for _, b := range bss {
		byBSSID[b.bssid] = b
		rd := radios[b.band]
		if rd == nil {
			rd = &radio{APRadio: model.APRadio{Band: b.band, Channel: model.Some(b.channel), WidthMHz: model.Some(b.width)}}
			if b.hasEIRP {
				// EIRP: transmit power including antenna gain, the only power figure in this table
				rd.TxPowerDBm = model.Some(b.eirp)
			}
			radios[b.band] = rd
			order = append(order, b.band)
		} else if ch, _ := rd.Channel.Get(); ch != b.channel {
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("the AP has two radios on the %s GHz band (channels %d and %d); only the first is reported", b.band, ch, b.channel))
			continue
		}
		if b.hasClients {
			rd.clients += b.clients
			rd.hasClients = true
		}
		if b.ssid == "" {
			continue
		}
		w := wlans[b.ssid]
		if w == nil {
			w = &model.APWLAN{SSID: b.ssid, BSSIDs: map[string]string{}}
			wlans[b.ssid] = w
			wlanOrder = append(wlanOrder, b.ssid)
		}
		if _, dup := w.BSSIDs[b.band]; !dup {
			w.Bands = append(w.Bands, b.band)
			w.BSSIDs[b.band] = b.bssid
		}
	}
	for _, band := range order {
		rd := radios[band]
		if rd.hasClients {
			rd.NumClients = model.Some(rd.clients)
		}
		snap.Radios = append(snap.Radios, rd.APRadio)
	}
	for _, ssid := range wlanOrder {
		snap.WLANs = append(snap.WLANs, *wlans[ssid])
	}

	for _, row := range assoc {
		mac, ok := model.NormalizeMAC(row["mac"])
		if !ok || !strings.Contains(row["Flags"], "A") {
			continue // not a client row, or not currently associated
		}
		bssid, _ := model.NormalizeMAC(row["bssid"])
		b, known := byBSSID[bssid]
		if !known {
			continue // associated to a BSS this AP does not report
		}
		c := model.APClient{MAC: mac, Band: b.band, BSSID: bssid, SSID: row["essid"], Channel: model.Some(b.channel),
			LastSeen: now, Proto: aos8Proto(row["phy"])}
		if v, err := strconv.Atoi(row["vlan-id"]); err == nil && v > 0 {
			c.VLAN = model.Some(v)
		}
		if d, ok := parseAOS8Duration(row["assoc. time"]); ok {
			c.UptimeSec = model.Some(d)
			c.AssocTime = now.Add(-time.Duration(d) * time.Second)
		}
		snap.Clients = append(snap.Clients, c)
	}
	sort.Slice(snap.Clients, func(i, j int) bool { return snap.Clients[i].MAC < snap.Clients[j].MAC })
	return snap, nil
}

// Close logs out of the controller. Safe to call twice.
func (r *AOS8Reader) Close(ctx context.Context) error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return r.Client.Close(ctx)
}

var _ connector.APReader = (*AOS8Reader)(nil)
