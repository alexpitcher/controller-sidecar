package bridge

import "testing"

func TestVAPCountersNeverDecreaseAndSurviveReconnects(t *testing.T) {
	var c vapCounters
	row := func(tx int64) []map[string]any {
		return []map[string]any{{"bssid": "aa:bb:cc:00:00:01", "essid": "x", "sta_table": []any{
			map[string]any{"mac": "aa:bb:cc:00:00:09", "tx_packets": tx, "tx_retries": int64(1)},
		}}}
	}
	v := row(100)
	c.apply(v)
	if v[0]["tx_packets"] != int64(0) {
		t.Fatalf("first sight counts nothing: %v", v[0]["tx_packets"])
	}
	v = row(150)
	c.apply(v)
	if v[0]["tx_packets"] != int64(50) {
		t.Fatalf("%v", v[0]["tx_packets"])
	}
	v = row(10) // reconnect: counters restarted
	c.apply(v)
	if v[0]["tx_packets"] != int64(60) || v[0]["wifi_tx_attempts"] != int64(60) {
		t.Fatalf("%v %v", v[0]["tx_packets"], v[0]["wifi_tx_attempts"])
	}
	v = []map[string]any{{"bssid": "aa:bb:cc:00:00:01", "essid": "x", "sta_table": []any{}}} // client left
	c.apply(v)
	if v[0]["tx_packets"] != int64(60) {
		t.Fatalf("a client leaving must not reduce the total: %v", v[0]["tx_packets"])
	}
}
