package mist

import "testing"

func TestCorrelateAttemptsFoldsOneClientsEvents(t *testing.T) {
	raw := []byte(`{"results":[
	 {"type":"CLIENT_DNS_OK","mac":"AA:BB:CC:00:00:01","timestamp":1700000003.5,"dns_latency":12},
	 {"type":"CLIENT_AUTHENTICATED","mac":"aabbcc000001","timestamp":1700000000,"band":"5","ssid":"Home","bssid":"aa:bb:cc:00:00:99","rssi":-55},
	 {"type":"CLIENT_AUTH_ASSOCIATION","mac":"aabbcc000001","timestamp":1700000000.2,"band":"5","channel":36,"time_since_assoc":180},
	 {"type":"CLIENT_IP_ASSIGNED","mac":"aabbcc000001","timestamp":1700000002,"dhcp_latency":0.25},
	 {"type":"CLIENT_ASSOCIATION_FAILURE","mac":"aabbcc000002","timestamp":1700000010000,"band":"24","ssid":"Home"},
	 {"type":"SOMETHING_ELSE","mac":"aabbcc000002","timestamp":1700000011}]}`)
	got := CorrelateAttempts(ParseClientEvents(raw))
	if len(got) != 2 {
		t.Fatalf("attempts = %d, want 2: %+v", len(got), got)
	}
	a := got[0]
	if !a.Success || a.MAC != "aa:bb:cc:00:00:01" || a.SSID != "Home" || a.Band != "5" || a.Channel != 36 ||
		a.AssocMs != 180 || a.IPMs != 250 || a.DNSMs != 12 || a.RSSI != -55 {
		t.Fatalf("success attempt wrong: %+v", a)
	}
	f := got[1]
	if f.Success || f.Failure != "assoc" || f.Band != "2.4" || f.At.Unix() != 1700000010 {
		t.Fatalf("failure attempt wrong (ms timestamp): %+v", f)
	}
}

func TestParseClientEventsSkipsJunk(t *testing.T) {
	if got := ParseClientEvents([]byte(`not json`)); got != nil {
		t.Fatalf("want nil, got %v", got)
	}
	if got := ParseClientEvents([]byte(`[{"type":"CLIENT_DNS_OK"},{"mac":"aabbcc000001"}]`)); len(got) != 0 {
		t.Fatalf("rows without mac/time kept: %v", got)
	}
}

func TestReassociationCountsAsAnAttempt(t *testing.T) {
	raw := []byte(`[{"type":"CLIENT_AUTH_REASSOCIATION","mac":"aabbcc000001","timestamp":1700000000,"band":"24","ssid":"Home","time_since_assoc":40},
	 {"type":"CLIENT_REASSOCIATION_FAILURE","mac":"aabbcc000002","timestamp":1700000005,"band":"6","ssid":"Home"}]`)
	got := CorrelateAttempts(ParseClientEvents(raw))
	if len(got) != 2 || !got[0].Success || got[0].Band != "2.4" || got[0].AssocMs != 40 || got[1].Failure != "assoc" {
		t.Fatalf("got %+v", got)
	}
}
