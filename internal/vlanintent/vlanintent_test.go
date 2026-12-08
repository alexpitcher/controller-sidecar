package vlanintent

import (
	"reflect"
	"testing"
)

const base = "switch.vlan.1.id=1\nswitch.vlan.1.mode=untagged\nswitch.vlan.1.status=enabled\nswitch.port.5.opmode=switch\nsystem.x=1\n"

const withVLANs = base +
	"switch.vlan.2.id=3901\nswitch.vlan.2.mode=tagged\nswitch.vlan.2.status=enabled\n" +
	"switch.vlan.3.id=3902\nswitch.vlan.3.mode=tagged\nswitch.vlan.3.status=enabled\n" +
	"switch.port.5.pvid=3901\nswitch.vlan.1.port.5.mode=exclude\nswitch.vlan.2.port.5.mode=untagged\nswitch.vlan.3.port.5.mode=exclude\n" +
	"switch.port.7.pvid=3901\nswitch.vlan.1.port.7.mode=tagged\nswitch.vlan.2.port.7.mode=untagged\nswitch.vlan.3.port.7.mode=tagged\n"

func kinds(ops []Op) []string {
	var s []string
	for _, o := range ops {
		s = append(s, o.String())
	}
	return s
}

func TestObservedLinesBecomeOps(t *testing.T) {
	ops := Diff(Parse(base), Parse(withVLANs))
	want := []string{"vlan-create vlan 3901", "vlan-create vlan 3902",
		"port-access port 5 vlan 3901", "port-access port 7 vlan 3901", "port-trunk-add port 7 vlan 3902"}
	if !reflect.DeepEqual(kinds(ops), want) {
		t.Fatalf("ops = %v", kinds(ops))
	}
}

func TestBaselineAndNoChangeWriteNothing(t *testing.T) {
	if ops := Diff(Parse(withVLANs), Parse(withVLANs)); len(ops) != 0 {
		t.Fatal(ops)
	}
}

func TestVLAN1AndOutOfRangeNeverBecomeOps(t *testing.T) {
	cur := base + "switch.vlan.2.id=30\nswitch.vlan.2.status=enabled\nswitch.port.5.pvid=30\nswitch.vlan.2.port.5.mode=untagged\n"
	if ops := Diff(Parse(base), Parse(cur)); len(ops) != 0 {
		t.Fatalf("only the reserved test range may be written: %v", kinds(ops))
	}
}

func TestLeavingAllTestVLANsRestoresThenDeletes(t *testing.T) {
	ops := Diff(Parse(withVLANs), Parse(base))
	want := []string{"port-restore port 5", "port-restore port 7", "vlan-delete vlan 3901", "vlan-delete vlan 3902"}
	if !reflect.DeepEqual(kinds(ops), want) {
		t.Fatalf("ops = %v", kinds(ops))
	}
}

// A tagged test VLAN taken from a port that keeps others is removed alone: the
// port is never restored and rebuilt, so the VLANs that stay never leave it (lab
// V4, 2026-12-08). Removed() is only for the cases that still need a restore.
func TestTaggedRemovalTakesOnlyThatVLANOut(t *testing.T) {
	cur := Parse(withVLANs)
	p := cur.Ports[7]
	prevTagged := append([]int(nil), p.Tagged...)
	if len(prevTagged) == 0 {
		t.Fatal("fixture has no tagged VLAN on port 7")
	}
	p.Tagged = nil
	cur.Ports[7] = p
	if r := Removed(Parse(withVLANs), cur); len(r) != 0 {
		t.Fatalf("a tagged-only loss must not be a restore: %v", r)
	}
	for _, op := range Diff(Parse(withVLANs), cur) {
		if op.Kind == "port-restore" || op.Kind == "port-trunk-add" {
			t.Fatalf("no restore or re-add may be planned: %v", kinds(Diff(Parse(withVLANs), cur)))
		}
	}
}

// Losing the native VLAN still needs the restore path.
func TestLosingTheNativeVLANStillRestores(t *testing.T) {
	cur := Parse(withVLANs)
	p := cur.Ports[5]
	p.Native = 0
	p.Tagged = []int{3902}
	cur.Ports[5] = p
	if r := Removed(Parse(withVLANs), cur); !reflect.DeepEqual(r, []int{5}) {
		t.Fatalf("removed = %v", r)
	}
}

// Observed 11.1.61: tagged_vlan_mgmt=custom gives explicit per-port lines (a
// native of VLAN 1 omits pvid); switching to auto REMOVES the per-port lines
// and the port inherits every VLAN tagged. Inherited membership is never
// written (it would trunk every created VLAN onto every port), so the second
// text restores the port instead.
func TestObservedCustomTaggingAndAutoInheritance(t *testing.T) {
	custom := base + "switch.vlan.2.id=3901\nswitch.vlan.2.mode=tagged\nswitch.vlan.2.status=enabled\n" +
		"switch.vlan.3.id=3902\nswitch.vlan.3.mode=tagged\nswitch.vlan.3.status=enabled\n" +
		"switch.vlan.1.port.6.mode=untagged\nswitch.vlan.2.port.6.mode=tagged\nswitch.vlan.3.port.6.mode=exclude\n"
	vlans := Parse(base + "switch.vlan.2.id=3901\nswitch.vlan.2.mode=tagged\nswitch.vlan.2.status=enabled\nswitch.vlan.3.id=3902\nswitch.vlan.3.mode=tagged\nswitch.vlan.3.status=enabled\n")
	ops := Diff(vlans, Parse(custom))
	if got := kinds(ops); !reflect.DeepEqual(got, []string{"port-trunk-add port 6 vlan 3901"}) {
		t.Fatalf("custom ops = %v", got)
	}
	if got := kinds(Diff(Parse(custom), vlans)); !reflect.DeepEqual(got, []string{"port-restore port 6"}) {
		t.Fatalf("auto ops = %v", got)
	}
}

// Live (D-069): access 3901 -> native default + 3901 tagged must restore first
// and must not be reported as a lost VLAN.
func TestAccessToTaggedRestoresFirstAndLosesNothing(t *testing.T) {
	v := "switch.vlan.2.id=3901\nswitch.vlan.2.mode=tagged\nswitch.vlan.2.status=enabled\n"
	access := Parse(base + v + "switch.port.20.pvid=3901\nswitch.vlan.2.port.20.mode=untagged\n")
	tagged := Parse(base + v + "switch.vlan.1.port.20.mode=untagged\nswitch.vlan.2.port.20.mode=tagged\n")
	if got := kinds(Diff(access, tagged)); !reflect.DeepEqual(got, []string{"port-restore port 20", "port-trunk-add port 20 vlan 3901"}) {
		t.Fatalf("ops = %v", got)
	}
	if r := Removed(access, tagged); len(r) != 0 {
		t.Fatalf("nothing was lost: %v", r)
	}
}

func TestOutsideRangeVLANsAreReportedNotDropped(t *testing.T) {
	text := "network_conf.0.id=3000\nnetwork_conf.0.enabled=enabled\nswitch.port.14.pvid=3000\nswitch.port.15.pvid=26\n"
	st := Parse(text)
	if st.Outside[14] != "native 3000" || st.Outside[15] != "native 26" {
		t.Fatalf("outside = %v", st.Outside)
	}
	if len(st.Ports) != 0 {
		t.Fatalf("nothing outside the range may become a write: %v", st.Ports)
	}
}

func TestNetworkDeletedWhileOnATrunkPortIsRemovedFromThePortFirst(t *testing.T) {
	after := base + "switch.vlan.2.id=3901\nswitch.vlan.2.mode=tagged\nswitch.vlan.2.status=enabled\n" +
		"switch.port.5.pvid=3901\nswitch.vlan.1.port.5.mode=exclude\nswitch.vlan.2.port.5.mode=untagged\n" +
		"switch.port.7.pvid=3901\nswitch.vlan.1.port.7.mode=tagged\nswitch.vlan.2.port.7.mode=untagged\n"
	want := []string{"port-trunk-remove port 7 vlan 3902", "vlan-delete vlan 3902"}
	if got := kinds(Diff(Parse(withVLANs), Parse(after))); !reflect.DeepEqual(got, want) {
		t.Fatalf("ops = %v", got)
	}
}
