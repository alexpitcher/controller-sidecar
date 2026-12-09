package render

import "testing"

func TestLLDPRowNamesCagesTheWayTheControllerDoes(t *testing.T) {
	for idx, want := range map[int]string{1: "Port 1", 24: "Port 24", 25: "QSFP28 1", 28: "QSFP28 4"} {
		if got := controllerPortName(idx); got != want {
			t.Errorf("%d: %q want %q", idx, got, want)
		}
	}
}
