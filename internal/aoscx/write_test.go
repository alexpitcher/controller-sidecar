package aoscx

import "testing"

func TestScopes(t *testing.T) {
	h := HomeScopeWith([]string{"1/1/23"})
	if !h.PortOK("1/1/5") || h.PortOK("1/1/23") || h.PortOK("1/1/25") || h.PortOK("1/1/30") || h.VLANOK(26) || !h.VLANOK(3901) {
		t.Fatal("home scope must stay narrow and honour configured uplinks")
	}
	l := LabScope([]string{"1/1/24"}, []int{10})
	if !l.PortOK("1/1/5") || !l.PortOK("1/1/28") || l.PortOK("1/1/24") || l.PortOK("2/1/1") || !l.VLANOK(26) || l.VLANOK(1) || l.VLANOK(10) || l.VLANOK(4095) {
		t.Fatal("lab scope: everything but the uplinks, VLAN 1 and the management VLAN")
	}
}

func TestProductionScopeAllowsRealVLANsButNotVLAN1OrManagement(t *testing.T) {
	set := NewUplinkSet([]string{"1/1/1", "1/1/24"}, true)
	sc := ProductionScopeSet(set, []int{254})
	for _, v := range []int{2, 10, 40, 61, 98, 255, 3901, 4094} {
		if !sc.VLANOK(v) {
			t.Errorf("VLAN %d must be allowed", v)
		}
	}
	if !sc.PortVLANOK(254) || sc.PortVLANOK(1) {
		t.Error("the management VLAN may be put on a port (owner), VLAN 1 never")
	}
	for _, v := range []int{0, 1, 254, 4095} {
		if sc.VLANOK(v) {
			t.Errorf("VLAN %d must be refused", v)
		}
	}
	if !sc.PortOK("1/1/18") || sc.PortOK("1/1/1") || sc.PortOK("1/1/24") || sc.PortOK("1/1/25") {
		t.Fatal("port scope changed: ports 2-24 only, never the AP port, uplinks or cages")
	}
}
