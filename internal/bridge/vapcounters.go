package bridge

import (
	"sync"
)

// vapCounters turns the per-station counters Mist reports (cumulative per
// association: they restart at a reconnect and vanish when a client leaves) into
// the per-VAP counters a real AP reports (cumulative since boot, never decreasing).
// The controller builds its Client activity, Network performance and TX-retries
// charts from the per-VAP counters (the test-bed record, 11.1.61: vap_table[].rx_bytes,
// tx_bytes, rx_packets, tx_packets, tx_retries, wifi_tx_attempts, ...).
type vapCounters struct {
	mu    sync.Mutex
	total map[string]map[string]int64 // VAP key -> counter -> running total
	last  map[string]int64            // VAP key + station mac + counter -> last seen
}

var vapCounterKeys = []string{"rx_bytes", "tx_bytes", "rx_packets", "tx_packets", "tx_retries"}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), true
	}
	return 0, false
}

// apply adds the counters onto every VAP row in place.
func (c *vapCounters) apply(vaps []map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.total == nil {
		c.total, c.last = map[string]map[string]int64{}, map[string]int64{}
	}
	for _, row := range vaps {
		key := asString(row["bssid"]) + "|" + asString(row["essid"])
		tot := c.total[key]
		if tot == nil {
			tot = map[string]int64{}
			c.total[key] = tot
		}
		if stas, ok := row["sta_table"].([]any); ok {
			for _, s := range stas {
				st, ok := s.(map[string]any)
				if !ok {
					continue
				}
				mac := asString(st["mac"])
				for _, k := range vapCounterKeys {
					cur, ok := asInt64(st[k])
					if !ok {
						continue
					}
					lk := key + "|" + mac + "|" + k
					prev, seen := c.last[lk]
					switch {
					case !seen:
						// first sight: what it carried before we looked is not ours to count
					case cur >= prev:
						tot[k] += cur - prev
					default:
						tot[k] += cur // the station reconnected: its counters restarted
					}
					c.last[lk] = cur
				}
			}
		}
		for _, k := range vapCounterKeys {
			row[k] = tot[k]
		}
		row["wifi_tx_attempts"] = tot["tx_packets"] + tot["tx_retries"]
		for _, k := range []string{"rx_dropped", "tx_dropped", "rx_errors", "tx_errors", "wifi_tx_dropped"} {
			row[k] = int64(0)
		}
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}
