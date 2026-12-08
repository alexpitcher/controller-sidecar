package aoscx

import (
	"encoding/json"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"testing"
)

func TestPortVLANPatchAllowsNullRestoreButNotOtherModes(t *testing.T) {
	allowed := PortVLANPATCHAllowed("v10.18")
	mk := func(body string) *http.Request {
		r, _ := http.NewRequest(http.MethodPatch, "https://sw.example/rest/v10.18/system/interfaces/1%2F1%2F6", strings.NewReader(body))
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
		return r
	}
	for body, want := range map[string]bool{
		`{"vlan_mode":null,"vlan_tag":null}`:    true, // restoring an implicit access port (observed)
		`{"vlan_mode":"access"}`:                true,
		`{"vlan_mode":"hybrid"}`:                false,
		`{"vlan_mode":"access","routing":true}`: false,
	} {
		if got := allowed(mk(body)); got != want {
			t.Errorf("%s: got %v want %v", body, got, want)
		}
	}
}

func TestLAGMembersParseAsObjectOrList(t *testing.T) {
	for name, raw := range map[string]string{
		"object": `{"1/1/27":{},"1/1/28":{}}`,
		"list":   `["/rest/v10.18/system/interfaces/1%2F1%2F27","/rest/v10.18/system/interfaces/1%2F1%2F28"]`,
	} {
		m := memberNames([]byte(raw))
		sort.Strings(m)
		if len(m) != 2 || m[0] != "1/1/27" || m[1] != "1/1/28" {
			t.Fatalf("%s: %v", name, m)
		}
	}
	if memberNames(nil) != nil {
		t.Fatal("no members is nil")
	}
}

func TestDOMUnitsMatchUniFi(t *testing.T) {
	var p model.Port
	pm := map[string]map[string]json.RawMessage{
		"common": {"temperature": json.RawMessage(`38.625`), "vcc": json.RawMessage(`3.3509`)},
		"1":      {"tx_bias": json.RawMessage(`6.352`), "rx_power": json.RawMessage(`0.4657`), "tx_power": json.RawMessage(`0.636`)},
	}
	applyDOM(&p, pm)
	rx, _ := p.SFPRxDBm.Get()
	tx, _ := p.SFPTxDBm.Get()
	tc, _ := p.SFPTempC.Get()
	if math.Abs(rx-(-3.32)) > 0.01 || math.Abs(tx-(-1.96)) > 0.01 || tc != 38.625 {
		t.Fatalf("rx=%v tx=%v temp=%v", rx, tx, tc)
	}
	var q model.Port
	applyDOM(&q, map[string]map[string]json.RawMessage{"1": {"rx_power": json.RawMessage(`0`)}})
	if q.SFPRxDBm.Known() {
		t.Fatal("zero mW has no dBm value")
	}
}
