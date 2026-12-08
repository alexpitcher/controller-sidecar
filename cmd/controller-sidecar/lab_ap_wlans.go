package main

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// wlanLister reads the site's WLANs from Mist at most every two minutes (one extra
// read-only request), keeping the last good list if a read fails.
type wlanLister struct {
	mu   sync.Mutex
	at   time.Time
	last []model.APWLAN
	warn bool

	// seen remembers the real BSSID of every (band, SSID) a client was observed
	// on, so a WLAN that is empty right now still gets its true address. It is
	// saved to path (when set) so a restart does not forget it.
	seen map[string]string
	path string
}

// learn records the BSSIDs real clients are on right now.
func (w *wlanLister) learn(clients []model.APClient, radios []model.APRadio) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen == nil {
		w.load()
	}
	changed := false
	for _, c := range clients {
		if c.Band == "" || c.BSSID == "" || c.SSID == "" {
			continue
		}
		k := c.Band + "|" + c.SSID
		if w.seen[k] != c.BSSID {
			w.seen[k] = c.BSSID
			changed = true
		}
		// The BSSID of a WLAN on a radio is that radio's base MAC plus the WLAN's slot
		// (1..15), the same slot on every radio (Mist, measured on the AP47: it
		// stayed the same across WLAN creates and deletes, disable/enable and an AP
		// reboot; lab #3 17:40Z). A client on one band therefore tells the BSSID on
		// the others.
		for _, r := range radios {
			if r.Band != c.Band {
				continue
			}
			if slot, ok := bssidSlot(r.MAC, c.BSSID); ok && w.seen["slot|"+c.SSID] != strconv.Itoa(slot) {
				w.seen["slot|"+c.SSID] = strconv.Itoa(slot)
				changed = true
			}
		}
	}
	if changed {
		w.save()
	}
}

func (w *wlanLister) load() {
	w.seen = map[string]string{}
	if w.path == "" {
		return
	}
	if b, err := os.ReadFile(w.path); err == nil {
		_ = json.Unmarshal(b, &w.seen)
	}
}

func (w *wlanLister) save() {
	if w.path == "" {
		return
	}
	b, _ := json.MarshalIndent(w.seen, "", "  ")
	if err := os.WriteFile(w.path, b, 0o600); err != nil {
		log.Printf("could not save the remembered BSSIDs: %v", err)
	}
}

// withBSSIDs returns the list with each WLAN's remembered BSSIDs filled in.
// The caller holds w.mu.
func (w *wlanLister) withBSSIDs(in []model.APWLAN, radios []model.APRadio) []model.APWLAN {
	if w.seen == nil {
		w.load()
	}
	out := make([]model.APWLAN, len(in))
	for i, x := range in {
		out[i] = x
		out[i].BSSIDs = map[string]string{}
		for _, b := range x.Bands {
			if v, ok := w.seen[b+"|"+x.SSID]; ok {
				out[i].BSSIDs[b] = v
				continue
			}
			if sl, ok := w.seen["slot|"+x.SSID]; ok {
				slot, _ := strconv.Atoi(sl)
				for _, r := range radios {
					if r.Band == b {
						if v, ok := bssidFromSlot(r.MAC, slot); ok {
							out[i].BSSIDs[b] = v
						}
					}
				}
			}
		}
	}
	return out
}

func (w *wlanLister) get(ctx context.Context, c *mist.Client, radios []model.APRadio) []model.APWLAN {
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Since(w.at) < 2*time.Minute {
		return w.withBSSIDs(w.last, radios)
	}
	list, err := c.GetWLANs(ctx)
	if err != nil {
		if !w.warn {
			w.warn = true
			log.Printf("mist: could not list WLANs, VAPs are reported only for SSIDs with clients: %v", err)
		}
		return w.withBSSIDs(w.last, radios)
	}
	w.at = time.Now()
	var out []model.APWLAN
	for _, x := range list {
		if x.SSID == "" || (x.Enabled != nil && !*x.Enabled) {
			continue
		}
		var bands []string
		for _, b := range x.Bands {
			switch b {
			case "24":
				bands = append(bands, "2.4")
			case "5":
				bands = append(bands, "5")
			case "6":
				bands = append(bands, "6")
			}
		}
		if len(bands) > 0 {
			out = append(out, model.APWLAN{SSID: x.SSID, Bands: bands})
		}
	}
	w.last = out
	return w.withBSSIDs(out, radios)
}

// bssidSlot returns the slot (1..15) of bssid on the radio with base MAC base, when
// they share their first five bytes.
func bssidSlot(base, bssid string) (int, bool) {
	b, ok1 := macBytes(base)
	x, ok2 := macBytes(bssid)
	if !ok1 || !ok2 || b[0] != x[0] || b[1] != x[1] || b[2] != x[2] || b[3] != x[3] || b[4] != x[4] || x[5] <= b[5] || x[5]-b[5] > 15 {
		return 0, false
	}
	return int(x[5] - b[5]), true
}

// bssidFromSlot is the BSSID of a WLAN in slot on the radio with base MAC base.
func bssidFromSlot(base string, slot int) (string, bool) {
	b, ok := macBytes(base)
	if !ok || slot < 1 || slot > 15 || int(b[5])+slot > 255 {
		return "", false
	}
	b[5] += byte(slot)
	return net.HardwareAddr(b[:]).String(), true
}

func macBytes(s string) ([6]byte, bool) {
	var out [6]byte
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 {
		return out, false
	}
	copy(out[:], hw)
	return out, true
}
