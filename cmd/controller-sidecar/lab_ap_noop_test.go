package main

import "testing"

func TestAllUnchanged(t *testing.T) {
	if !allUnchanged("unchanged; unchanged") || !allUnchanged("unchanged") {
		t.Fatal("all-unchanged steps must be reported as nothing written")
	}
	if allUnchanged("unchanged; was true, verified=true") || allUnchanged("") {
		t.Fatal("any real write (or no result) must not be reported as nothing written")
	}
}
