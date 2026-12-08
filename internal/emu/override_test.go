package emu

import "testing"

// Values the controller was observed to show for these speed lists (lab, 11.1.61).
func TestSpeedCapsMatchWhatTheControllerAccepted(t *testing.T) {
	if g := SpeedCapsOf([]int64{100, 1000, 2500, 5000}); g != 1048808 {
		t.Fatalf("copper: %d", g)
	}
	if g := SpeedCapsOf([]int64{1000, 10000, 25000, 50000}); g != 1089824 {
		t.Fatalf("cage: %d", g)
	}
	if SpeedCapsOf(nil) != 0 {
		t.Fatal("unknown must stay 0")
	}
}
