package render

import (
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

func TestAssocEventsLandOnAReportedVAPOnly(t *testing.T) {
	byBand := map[string]obsRadio{"5": {persona: unifi.RadioDesc{Radio: "na", Name: "wifi1"}}}
	vaps := []map[string]any{{"essid": "Home", "radio": "na", "name": "wlan3"}}
	at := time.Unix(1700000000, 0)
	ev := assocEvents([]model.APAttempt{
		{MAC: "aa:bb:cc:00:00:01", SSID: "Home", Band: "5", At: at, Success: true, AssocMs: 180, IPMs: 250, RSSI: -55},
		{MAC: "aa:bb:cc:00:00:01", SSID: "Other", Band: "5", At: at, Success: true},
		{MAC: "aa:bb:cc:00:00:02", SSID: "Home", Band: "5", At: at, Failure: "auth"},
	}, vaps, byBand, map[string]string{"Home": "5f0000000000000000000001"})
	if len(ev) != 2 {
		t.Fatalf("events = %d, want 2 (unknown SSID dropped)", len(ev))
	}
	e := ev[0]
	if e["message_type"] != "STA_ASSOC_TRACKER" || e["wlanconf_id"] != "5f0000000000000000000001" || e["bw"] != 80 || e["vap"] != "wlan3" || e["radio"] != "na" || e["event_type"] != "success" ||
		e["assoc_delta"] != int64(180000) || e["ip_delta"] != int64(430000) {
		t.Fatalf("success event wrong: %v", e)
	}
	if ev[1]["event_type"] != "failure" || ev[1]["auth_failures"] != 1 || ev[1]["event_id"] == e["event_id"] {
		t.Fatalf("failure event wrong: %v", ev[1])
	}
}

func TestDeltasAreCumulative(t *testing.T) {
	ev := map[string]any{}
	addDeltas(ev, model.APAttempt{AssocMs: 32, IPSinceAssocMs: 130, IPMs: 13, DNSMs: 17})
	// handshake = 130-32-13 = 85
	if ev["assoc_delta"] != int64(32000) || ev["wpa_auth_delta"] != int64(117000) || ev["ip_delta"] != int64(130000) || ev["traffic_delta"] != int64(147000) {
		t.Fatalf("deltas wrong: %v", ev)
	}
	none := map[string]any{}
	addDeltas(none, model.APAttempt{})
	if len(none) != 0 {
		t.Fatalf("an unmeasured attempt must send no marks: %v", none)
	}
}
