// Package junostest is a fake Junos switch for tests: an SSH server whose
// "netconf" subsystem answers the requests the junos connector sends.
//
// It was written from Juniper's documentation, YANG modules and other
// people's recordings (docs/38, docs/SOURCES.md 67 to 76), NOT from a device
// this project has read. Where a real device answers differently, the fake is
// what is wrong.
package junostest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Credentials of the fake. Made up for the tests.
const (
	User     = "sidecar-ro"
	Password = "test-junos-password"
	// WriteUser may also lock and change the configuration.
	WriteUser     = "sidecar-rw"
	WritePassword = "test-junos-rw-password"
	Hostname      = "lab-ex"
)

// IfCfg is one interface's configuration.
type IfCfg struct {
	Description string
	Disable     bool
	// Mode is "access" or "trunk"; "" = no family ethernet-switching.
	Mode string
	// Members are the VLANs under "vlan members", as written (names or ids).
	Members []string
	// Native is native-vlan-id (0 = none).
	Native int
	// AE is the aggregate this interface is a member of ("ae0").
	AE string
	// Unit and Family: unit 0 and family ethernet-switching exist. Both are
	// implied by a Mode or a member.
	Unit, Family bool
}

func (c *IfCfg) switching() bool { return c.Family || c.Mode != "" || len(c.Members) > 0 }

// Config is the part of the configuration the fake keeps.
type Config struct {
	Ifaces map[string]*IfCfg
	// VLANs are name -> id.
	VLANs map[string]int
	// VLANDesc are the VLANs' descriptions, by name.
	VLANDesc map[string]string
	// PoE are the entries of [edit poe]: an interface name or "all", and
	// whether the entry carries "disable".
	PoE map[string]bool
}

// poeOff reports whether PoE is off for a port: its own entry, else "all".
func (c Config) poeOff(port string) bool {
	if off, ok := c.PoE[port]; ok {
		return off
	}
	off, ok := c.PoE["all"]
	return !ok || off
}

func (c Config) clone() Config {
	out := Config{Ifaces: map[string]*IfCfg{}, VLANs: map[string]int{}, VLANDesc: map[string]string{}, PoE: map[string]bool{}}
	for k, v := range c.Ifaces {
		cp := *v
		cp.Members = append([]string(nil), v.Members...)
		out.Ifaces[k] = &cp
	}
	for k, v := range c.VLANs {
		out.VLANs[k] = v
	}
	for k, v := range c.PoE {
		out.PoE[k] = v
	}
	for k, v := range c.VLANDesc {
		out.VLANDesc[k] = v
	}
	return out
}

// Port is one physical interface's hardware and state.
type Port struct {
	Name   string
	Media  string // "Copper", "Fiber" or "" (not reported)
	LinkUp bool
	// Speed and Duplex are what the device prints ("1000mbps", "Auto").
	Speed, Duplex string
	Autoneg       bool
	// LocalSpeed and PartnerSpeed fill the autonegotiation block ("1000 Mbps").
	LocalSpeed, PartnerSpeed string
	RxBytes, TxBytes         int64
	RxPackets, TxPackets     int64
	RxBps, TxBps             int64
	RxErrors, TxErrors       int64
	RxDrops, TxDrops         int64
	// PoE is nil for a port without PoE.
	PoE *PoE
	// Xcvr is the transceiver in a cage; nil = empty.
	Xcvr *Xcvr
}

// PoE is one port's PoE state as the device prints it.
type PoE struct {
	Status, Limit, Power, Class string
}

// Xcvr is one transceiver.
type Xcvr struct {
	Part, Serial, Description string
	TempC, Volts, BiasMA      string
	TxDBm, RxDBm              string
}

// MAC is one row of the switching table.
type MAC struct {
	MAC, VLAN, Interface string
	Static               bool
}

// Neighbor is one LLDP neighbour.
type Neighbor struct {
	Local, Parent              string
	ChassisSubtype, Chassis    string
	PortSubtype, PortID        string
	PortDescription            string
	SystemName, SystemDesc     string
	CapsSupported, CapsEnabled string
	Management                 string
}

// Member is one virtual chassis member.
type Member struct {
	ID            int
	Status, Model string
	Role          string
}

// State is everything the fake reports. Tests change it through Fake.Set.
type State struct {
	Model string // chassis description
	// ProductModel is what "show version" calls the device (the chassis
	// description in lower case when empty); OSName its software family
	// ("junos" when empty; a firewall says "junos-es").
	ProductModel, OSName string
	Version              string
	// ELS selects the newer form of the switching and VLAN replies.
	ELS bool
	// BriefMAC nests the ELS MAC entries as the brief form does.
	BriefMAC bool
	// OldLLDP makes the device know only the older per-port neighbour request.
	OldLLDP   bool
	Ports     []*Port
	Cfg       Config
	MACs      []MAC
	Neighbors []Neighbor
	// LACP are the aggregates that run LACP; the value lists the members
	// that are collecting and distributing.
	LACP      map[string][]string
	PoEBudget string
	Members   []Member
	ChassisID string
	UptimeSec int64
	// CPUIdle is the 1 minute idle figure; the 5 second one is CPUIdle5s.
	CPUIdle   int
	CPUIdle5s int
	// NoCPUAverages leaves out the 1, 5 and 15 minute figures (older releases).
	NoCPUAverages bool
	MemUtil       int
	// Replies, when set, replaces the modelled device for reads: a request is
	// answered with the recorded reply under its name (or "name:argument" for
	// a request about one interface), and a request with no recording is
	// refused. A recording is the output of "show ... | display xml".
	Replies map[string]string
	// Refuse makes a request fail with this message.
	Refuse map[string]string
	// Write changes how the configuration requests behave.
	Write WriteKnobs
}

// Fake is the device.
type Fake struct {
	ln  net.Listener
	key ssh.Signer
	// ecdsa is the device's second host key: a Junos device has one per algorithm.
	ecdsa ssh.Signer

	mu       sync.Mutex
	st       State
	requests []string
	sessions int
	open     int
	w        writeState
}

// New starts a fake of a fixed switch with 24 copper ports (ge-0/0/0 to 23)
// and four SFP+ cages (xe-0/1/0 to 3), PoE, one aggregate (ae0: ge-0/0/22 and
// 23, LACP), learned addresses and two neighbours. It stops when the test ends.
func New(t testing.TB) *Fake {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecSigner, err := ssh.NewSignerFromKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	f := &Fake{key: signer, ecdsa: ecSigner, st: defaultState()}
	conf := &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		f.mu.Lock()
		refuse := f.w.refuseLogins
		f.mu.Unlock()
		if !refuse && ((m.User() == User && string(pw) == Password) || (m.User() == WriteUser && string(pw) == WritePassword)) {
			return nil, nil
		}
		return nil, fmt.Errorf("login refused")
	}}
	conf.AddHostKey(ecSigner)
	conf.AddHostKey(signer)
	if f.ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.ln.Close() })
	go func() {
		for {
			c, err := f.ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c, conf)
		}
	}()
	return f
}

func defaultState() State {
	st := State{Model: "EX2300-24P", Version: "23.2R1.14", ELS: true, PoEBudget: "370.00W", ChassisID: "02:00:00:00:10:00",
		UptimeSec: 86400, CPUIdle: 93, CPUIdle5s: 40, MemUtil: 41, LACP: map[string][]string{"ae0": {"ge-0/0/22"}}, Refuse: map[string]string{},
		Cfg: Config{Ifaces: map[string]*IfCfg{}, VLANs: map[string]int{"default": 1, "users": 20, "voice": 30}, VLANDesc: map[string]string{}, PoE: map[string]bool{"all": false}}}
	for i := 0; i < 24; i++ {
		name := fmt.Sprintf("ge-0/0/%d", i)
		p := &Port{Name: name, Media: "Copper", Speed: "Auto", Duplex: "Auto", Autoneg: true, PoE: &PoE{Status: "OFF", Limit: "15.4W", Power: "0.0W", Class: "not-applicable"}}
		st.Cfg.Ifaces[name] = &IfCfg{Mode: "access", Members: []string{"default"}}
		st.Ports = append(st.Ports, p)
	}
	for i := 0; i < 4; i++ {
		name := fmt.Sprintf("xe-0/1/%d", i)
		st.Ports = append(st.Ports, &Port{Name: name, Media: "Fiber", Speed: "10Gbps", Duplex: "Full-Duplex"})
		st.Cfg.Ifaces[name] = &IfCfg{Mode: "trunk", Members: []string{"users", "voice"}, Native: 1}
	}
	up := func(i int, rx, tx int64) {
		p := st.Ports[i]
		p.LinkUp, p.LocalSpeed, p.PartnerSpeed = true, "1000 Mbps", "1000 Mbps"
		p.RxBytes, p.TxBytes, p.RxPackets, p.TxPackets = rx, tx, rx/100, tx/100
		p.RxBps, p.TxBps = 8000, 16000
	}
	up(0, 1000000, 2000000)
	st.Ports[0].PoE = &PoE{Status: "ON", Limit: "30.0W", Power: "5.3W", Class: "4"}
	st.Cfg.Ifaces["ge-0/0/0"].Description = "synthetic-ap"
	up(1, 300, 400)
	st.Cfg.Ifaces["ge-0/0/1"].Members = []string{"users"}
	st.Ports[1].RxErrors, st.Ports[1].TxDrops = 3, 7
	st.Cfg.Ifaces["ge-0/0/5"].Disable = true
	st.Cfg.PoE["ge-0/0/6"] = true
	up(22, 5000, 6000)
	up(23, 0, 0)
	for _, n := range []string{"ge-0/0/22", "ge-0/0/23"} {
		st.Cfg.Ifaces[n] = &IfCfg{AE: "ae0"}
	}
	st.Cfg.Ifaces["ae0"] = &IfCfg{Mode: "trunk", Members: []string{"users"}}
	st.Ports[24].LinkUp = true
	st.Ports[24].RxBytes, st.Ports[24].TxBytes = 9000000, 8000000
	st.Ports[24].Xcvr = &Xcvr{Part: "740-000000", Serial: "SYNTHETICXCVR1", Description: "SFP+-10G-SR", TempC: "45", Volts: "3.3150", BiasMA: "44.298", TxDBm: "-1.35", RxDBm: "-3.42"}
	st.MACs = []MAC{
		{MAC: "02:00:00:00:00:01", VLAN: "default", Interface: "ge-0/0/0.0"},
		{MAC: "02:00:00:00:00:02", VLAN: "users", Interface: "ge-0/0/1.0", Static: true},
		{MAC: "02:00:00:00:00:03", VLAN: "users", Interface: "ae0.0"},
		{MAC: "02:00:00:00:00:04", VLAN: "users", Interface: "irb.20"},
	}
	st.Neighbors = []Neighbor{
		{Local: "ge-0/0/0", Parent: "-", ChassisSubtype: "Mac address", Chassis: "02:00:00:00:aa:01", PortSubtype: "Mac address", PortID: "02:00:00:00:aa:01",
			PortDescription: "eth0", SystemName: "synthetic-ap", SystemDesc: "a test access point", CapsSupported: "Bridge WLAN Access Point Router", CapsEnabled: "Bridge WLAN Access Point", Management: "192.0.2.21"},
		{Local: "xe-0/1/0", Parent: "-", ChassisSubtype: "Mac address", Chassis: "02:00:00:00:bb:01", PortSubtype: "Interface name", PortID: "xe-0/0/47",
			PortDescription: "to lab-ex", SystemName: "synthetic-core", SystemDesc: "a test core switch", CapsSupported: "Bridge Router", CapsEnabled: "Bridge Router", Management: "192.0.2.1"},
	}
	return st
}

// Addr is host:port of the SSH server.
func (f *Fake) Addr() string { return f.ln.Addr().String() }

// HostKey is the server's host key fingerprint ("SHA256:...").
func (f *Fake) HostKey() string { return ssh.FingerprintSHA256(f.key.PublicKey()) }

// ECDSAHostKey is the fingerprint of the server's ECDSA host key, the one a
// client that states no preference is offered.
func (f *Fake) ECDSAHostKey() string { return ssh.FingerprintSHA256(f.ecdsa.PublicKey()) }

// Set changes the device's state.
func (f *Fake) Set(fn func(*State)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.st)
}

// Config is a copy of the active configuration.
func (f *Fake) Config() Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st.Cfg.clone()
}

// Requests are the names of the requests received, in order.
func (f *Fake) Requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

// Sessions is how many NETCONF sessions were opened.
func (f *Fake) Sessions() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions
}

// Open is how many NETCONF sessions are open now. The fake learns that a
// session ended a moment after the client ended it: wait for it with a
// deadline, do not read it once.
func (f *Fake) Open() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open
}

// conn is one NETCONF session.
type conn struct {
	user string
	ch   ssh.Channel
	// cand is this session's view of the candidate while it holds the lock.
	locked bool
}

func (f *Fake) serve(nc net.Conn, conf *ssh.ServerConfig) {
	defer nc.Close()
	sc, chans, reqs, err := ssh.NewServerConn(nc, conf)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			newCh.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, creqs, err := newCh.Accept()
		if err != nil {
			return
		}
		start := make(chan bool, 1)
		go func() {
			for r := range creqs {
				ok := r.Type == "subsystem" && len(r.Payload) >= 4 && string(r.Payload[4:]) == "netconf"
				r.Reply(ok, nil)
				if ok {
					start <- true
				}
			}
		}()
		go func() {
			if !<-start {
				return
			}
			c := &conn{user: sc.User(), ch: ch}
			f.session(c)
			f.sessionEnded(c)
			ch.Close()
		}()
	}
}

const frameEnd = "]]>]]>"

func (f *Fake) session(c *conn) {
	f.mu.Lock()
	f.sessions++
	f.open++
	id := f.sessions
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.open--
		f.mu.Unlock()
	}()
	fmt.Fprintf(c.ch, `<hello xmlns="urn:ietf:params:xml:ns:netconf:base:1.0">
  <capabilities>
    <capability>urn:ietf:params:netconf:base:1.0</capability>
    <capability>urn:ietf:params:netconf:capability:candidate:1.0</capability>
    <capability>urn:ietf:params:netconf:capability:confirmed-commit:1.0</capability>
    <capability>http://xml.juniper.net/netconf/junos/1.0</capability>
  </capabilities>
  <session-id>%d</session-id>
</hello>
%s
`, 4000+id, frameEnd)
	var buf []byte
	chunk := make([]byte, 8192)
	hello := false
	for {
		n, err := c.ch.Read(chunk)
		buf = append(buf, chunk[:n]...)
		for {
			i := bytes.Index(buf, []byte(frameEnd))
			if i < 0 {
				break
			}
			frame := buf[:i]
			buf = buf[i+len(frameEnd):]
			if !hello {
				hello = true
				continue
			}
			reply, done := f.handle(c, frame)
			io.WriteString(c.ch, reply+"\n"+frameEnd+"\n")
			if done {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// el is a request element.
type el struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Text    string     `xml:",chardata"`
	Kids    []el       `xml:",any"`
}

func (e el) kid(name string) (el, bool) {
	for _, k := range e.Kids {
		if k.XMLName.Local == name {
			return k, true
		}
	}
	return el{}, false
}

func (e el) attr(name string) string {
	for _, a := range e.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

const replyOpen = `<rpc-reply xmlns="urn:ietf:params:xml:ns:netconf:base:1.0" xmlns:junos="http://xml.juniper.net/junos/23.2R1.14/junos"`

func rpcError(msg string) string {
	return "<rpc-error>\n<error-type>protocol</error-type>\n<error-tag>operation-failed</error-tag>\n<error-severity>error</error-severity>\n<error-message>\n" + esc(msg) + "\n</error-message>\n</rpc-error>"
}

func esc(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// handle answers one <rpc>. done is true after close-session.
func (f *Fake) handle(c *conn, frame []byte) (reply string, done bool) {
	var rpc el
	// A character reference is refused: a vJunos-switch 24.4R2 took "&#xA;"
	// between two configuration statements for something other than a line
	// break and read them as one line (lab, 2026-12-11). The connector must
	// send line breaks and quotes as they are.
	if bytes.Contains(frame, []byte("&#")) {
		return replyOpen + ">\n" + rpcError("syntax error") + "\n</rpc-reply>", false
	}
	if err := xml.Unmarshal(bytes.TrimSpace(frame), &rpc); err != nil || rpc.XMLName.Local != "rpc" || len(rpc.Kids) != 1 {
		return replyOpen + ">\n" + rpcError("syntax error") + "\n</rpc-reply>", false
	}
	req := rpc.Kids[0]
	name := req.XMLName.Local
	open := replyOpen + ` message-id="` + esc(rpc.attr("message-id")) + `">` + "\n"
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, name)
	if msg, ok := f.st.Refuse[name]; ok {
		return open + rpcError(msg) + "\n</rpc-reply>", false
	}
	if name == "close-session" {
		return open + "<ok/>\n</rpc-reply>", true
	}
	if f.st.Replies != nil && strings.HasPrefix(name, "get-") && name != "get-configuration" {
		key := name
		for _, k := range req.Kids {
			if v := strings.TrimSpace(k.Text); v != "" {
				if _, ok := f.st.Replies[name+":"+v]; ok {
					key = name + ":" + v
				}
			}
		}
		raw, ok := f.st.Replies[key]
		if !ok {
			return open + rpcError("syntax error") + "\n</rpc-reply>", false
		}
		return open + recorded(raw) + "\n</rpc-reply>", false
	}
	body, ok := f.read(name, req)
	if !ok {
		body, ok = f.write(c, name, req)
	}
	if !ok {
		body = rpcError("syntax error")
	}
	return open + body + "\n</rpc-reply>", false
}

// t wraps a value the way Junos prints it: on its own line.
func t(name, value string) string {
	return "<" + name + ">\n" + esc(value) + "\n</" + name + ">\n"
}

func (f *Fake) portList() []*Port { return f.st.Ports }

func (f *Fake) aeNames() []string {
	set := map[string]bool{}
	for n := range f.st.Cfg.Ifaces {
		if strings.HasPrefix(n, "ae") {
			set[n] = true
		}
	}
	var out []string
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// read answers the operational requests.
func (f *Fake) read(name string, req el) (string, bool) {
	st := &f.st
	var b strings.Builder
	switch name {
	case "get-software-information":
		pm, osn := st.ProductModel, st.OSName
		if pm == "" {
			pm = strings.ToLower(st.Model)
		}
		if osn == "" {
			osn = "junos"
		}
		b.WriteString("<software-information>\n" + t("host-name", Hostname) + t("product-model", pm) + t("product-name", strings.ToLower(pm)) + t("os-name", osn) + t("junos-version", st.Version) + "</software-information>")
	case "get-chassis-inventory":
		b.WriteString(`<chassis-inventory xmlns="http://xml.juniper.net/junos/23.2R1.14/junos-chassis">` + "\n" + `<chassis junos:style="inventory">` + "\n" + t("name", "Chassis") + t("serial-number", "SYNTHETICSERIAL1") + t("description", st.Model))
		type key struct{ fpc, pic string }
		xc := map[key][]string{}
		var keys []key
		for _, p := range st.Ports {
			if p.Xcvr == nil {
				continue
			}
			parts := strings.Split(p.Name[strings.IndexByte(p.Name, '-')+1:], "/")
			k := key{parts[0], parts[1]}
			if xc[k] == nil {
				keys = append(keys, k)
			}
			xc[k] = append(xc[k], "<chassis-sub-sub-module>\n"+t("name", "Xcvr "+parts[2])+t("version", "REV 01")+t("part-number", p.Xcvr.Part)+t("serial-number", p.Xcvr.Serial)+t("description", p.Xcvr.Description)+"</chassis-sub-sub-module>\n")
		}
		fpcs := map[string][]key{}
		for _, k := range keys {
			fpcs[k.fpc] = append(fpcs[k.fpc], k)
		}
		for fpc, ks := range fpcs {
			b.WriteString("<chassis-module>\n" + t("name", "FPC "+fpc) + t("description", st.Model))
			for _, k := range ks {
				b.WriteString("<chassis-sub-module>\n" + t("name", "PIC "+k.pic) + strings.Join(xc[k], "") + "</chassis-sub-module>\n")
			}
			b.WriteString("</chassis-module>\n")
		}
		b.WriteString("</chassis>\n</chassis-inventory>")
	case "get-virtual-chassis-information":
		if len(st.Members) == 0 {
			return "", false // a device that is no virtual chassis does not know the request
		}
		b.WriteString("<virtual-chassis-information>\n<virtual-chassis-id-information>\n" + t("virtual-chassis-id", "0000.0000.0001") + "</virtual-chassis-id-information>\n" + `<member-list junos:style="single-slot">` + "\n")
		for _, m := range st.Members {
			b.WriteString("<member>\n" + t("member-status", m.Status) + t("member-id", strconv.Itoa(m.ID)) + t("fpc-slot", fmt.Sprintf("(FPC %d)", m.ID)) + t("member-model", m.Model) + t("member-role", m.Role) + "</member>\n")
		}
		b.WriteString("</member-list>\n</virtual-chassis-information>")
	case "get-route-engine-information":
		b.WriteString(`<route-engine-information xmlns="http://xml.juniper.net/junos/23.2R1.14/junos-chassis">` + "\n<route-engine>\n" + t("slot", "0") + t("mastership-state", "master") + t("status", "OK") +
			`<temperature junos:celsius="38">38 degrees C / 100 degrees F</temperature>` + "\n" + t("memory-buffer-utilization", strconv.Itoa(st.MemUtil)) + t("cpu-user", "4") + t("cpu-idle", strconv.Itoa(st.CPUIdle5s)) + func() string {
			if st.NoCPUAverages {
				return ""
			}
			return t("cpu-user1", "4") + t("cpu-idle1", strconv.Itoa(st.CPUIdle)) + t("cpu-idle2", "95") + t("cpu-idle3", "96")
		}() +
			fmt.Sprintf(`<up-time junos:seconds="%d">1 day</up-time>`, st.UptimeSec) + "\n</route-engine>\n</route-engine-information>")
	case "get-lacp-interface-information":
		// as a vJunos-switch 24.4R2 answers: member names without a unit
		b.WriteString("<lacp-interface-information-list>\n")
		for _, ae := range f.aeNames() {
			active, ok := st.LACP[ae]
			if !ok {
				continue
			}
			on := map[string]bool{}
			for _, a := range active {
				on[a] = true
			}
			var members []string
			for _, p := range st.Ports {
				if c := st.Cfg.Ifaces[p.Name]; c != nil && c.AE == ae {
					members = append(members, p.Name)
				}
			}
			b.WriteString("<lacp-interface-information>\n<lag-lacp-header>\n" + t("aggregate-name", ae) + "</lag-lacp-header>\n")
			for i, m := range members {
				if i > 0 {
					// seen on the vJunos-switch: a member's row without its role
					b.WriteString("<lag-lacp-state>\n" + t("name", m) + "</lag-lacp-state>\n")
					continue
				}
				for _, role := range []string{"Actor", "Partner"} {
					b.WriteString("<lag-lacp-state>\n" + t("name", m) + t("lacp-role", role) + t("lacp-expired", "No") + t("lacp-timeout", "Fast") + t("lacp-activity", "Active") + "</lag-lacp-state>\n")
				}
			}
			for _, m := range members {
				mux := "Detached"
				if on[m] {
					mux = "Collecting distributing"
				}
				b.WriteString("<lag-lacp-protocol>\n" + t("name", m) + t("lacp-receive-state", "Current") + t("lacp-transmit-state", "Fast periodic") + t("lacp-mux-state", mux) + "</lag-lacp-protocol>\n")
			}
			b.WriteString("</lacp-interface-information>\n")
		}
		b.WriteString("</lacp-interface-information-list>")
	case "get-lldp-local-info":
		b.WriteString("<lldp-local-info>\n" + t("lldp-local-chassis-id", st.ChassisID) + t("lldp-local-system-name", Hostname) + "</lldp-local-info>")
	case "get-interface-information":
		b.WriteString(`<interface-information xmlns="http://xml.juniper.net/junos/23.2R1.14/junos-interface" junos:style="normal">` + "\n")
		for _, p := range st.Ports {
			b.WriteString(f.ifXML(p))
		}
		for _, ae := range f.aeNames() {
			b.WriteString(f.aeXML(ae))
		}
		// pseudo and management interfaces a real device also lists
		for _, n := range []string{"me0", "vme", "irb", "lo0", "bme0", "jsrv", "vlan"} {
			b.WriteString("<physical-interface>\n" + t("name", n) + `<admin-status junos:format="Enabled">up</admin-status>` + "\n" + t("oper-status", "up") + "</physical-interface>\n")
		}
		b.WriteString("</interface-information>")
	case "get-vlan-information":
		b.WriteString(f.vlanXML(req))
	case "get-ethernet-switching-table-information":
		b.WriteString(f.macXML())
	case "get-lldp-neighbors-information":
		b.WriteString(`<lldp-neighbors-information junos:style="brief">` + "\n")
		for _, n := range st.Neighbors {
			local := t("lldp-local-port-id", n.Local)
			if st.OldLLDP {
				local = t("lldp-local-interface", n.Local+".0")
			}
			b.WriteString("<lldp-neighbor-information>\n" + local + t("lldp-local-parent-interface-name", n.Parent) + t("lldp-remote-chassis-id-subtype", n.ChassisSubtype) + t("lldp-remote-chassis-id", n.Chassis) +
				t("lldp-remote-port-description", n.PortDescription) + t("lldp-remote-system-name", n.SystemName) + "</lldp-neighbor-information>\n")
		}
		b.WriteString("</lldp-neighbors-information>")
	case "get-lldp-interface-neighbors", "get-lldp-interface-neighbors-information":
		arg := "interface-device"
		if name == "get-lldp-interface-neighbors-information" {
			arg = "interface-name"
		}
		if st.OldLLDP != (name == "get-lldp-interface-neighbors-information") {
			return "", false
		}
		want, ok := req.kid(arg)
		if !ok {
			return "", false
		}
		b.WriteString(`<lldp-neighbors-information junos:style="detail">` + "\n")
		for _, n := range st.Neighbors {
			asked := strings.TrimSpace(want.Text)
			if (st.OldLLDP && asked != n.Local+".0") || (!st.OldLLDP && asked != n.Local) {
				continue
			}
			b.WriteString("<lldp-neighbor-information>\n" + t("lldp-index", "1") + t("lldp-ttl", "120") + t("lldp-local-interface", n.Local) + t("lldp-local-parent-interface-name", n.Parent) + t("lldp-local-port-id", "600") +
				t("lldp-remote-chassis-id-subtype", n.ChassisSubtype) + t("lldp-remote-chassis-id", n.Chassis) + t("lldp-remote-port-id-subtype", n.PortSubtype) + t("lldp-remote-port-id", n.PortID) +
				t("lldp-remote-port-description", n.PortDescription) + t("lldp-remote-system-name", n.SystemName) + "<lldp-system-description>\n" + t("lldp-remote-system-description", n.SystemDesc) + "</lldp-system-description>\n" +
				t("lldp-remote-system-capabilities-supported", n.CapsSupported+" ") + t("lldp-remote-system-capabilities-enabled", n.CapsEnabled+" ") + "<lldp-remote-management-address-info>\n" + t("lldp-remote-management-address-type", "IPv4(1)") + t("lldp-remote-management-address", n.Management) + "</lldp-remote-management-address-info>\n" +
				"</lldp-neighbor-information>\n")
		}
		b.WriteString("</lldp-neighbors-information>")
	case "get-poe-interface-information":
		any := false
		b.WriteString("<poe>\n")
		for _, p := range st.Ports {
			if p.PoE == nil {
				continue
			}
			any = true
			enabled, status := "Enabled", p.PoE.Status
			if st.Cfg.poeOff(p.Name) {
				enabled, status = "Disabled", "Disabled"
			}
			b.WriteString("<interface-information>\n" + t("interface-name", p.Name) + t("interface-enabled", enabled) + t("interface-status", status) + t("interface-power-limit", p.PoE.Limit) +
				"<interface-lldp-negotiation-power>  </interface-lldp-negotiation-power>\n" + t("interface-priority", "Low") + t("interface-power", p.PoE.Power) + "<interface-asterisk> </interface-asterisk>\n" + t("interface-class", p.PoE.Class) + "</interface-information>\n")
		}
		b.WriteString("</poe>")
		if !any {
			// as a vJunos-switch 24.4R2 answers: a warning and no data
			return "<rpc-error>\n<error-severity>warning</error-severity>\n<error-message>\nsatellite-platform-management-process subsystem not running - not needed by configuration.\n</error-message>\n</rpc-error>", true
		}
	case "get-poe-controller-information":
		b.WriteString("<poe>\n<controller-information>\n" + t("controller-number", "0") + t("controller-maxpower", st.PoEBudget) + t("controller-power", "5.30W") + "</controller-information>\n</poe>")
	case "get-interface-optics-diagnostics-information":
		b.WriteString("<interface-information>\n")
		for _, p := range st.Ports {
			if x := p.Xcvr; x != nil {
				b.WriteString("<physical-interface>\n" + t("name", p.Name) + "<optics-diagnostics>\n" + t("laser-bias-current", x.BiasMA) + t("laser-output-power-dbm", x.TxDBm) + t("module-temperature", x.TempC+" degrees C / 113 degrees F") +
					t("module-voltage", x.Volts) + t("rx-signal-avg-optical-power-dbm", x.RxDBm) + "</optics-diagnostics>\n</physical-interface>\n")
			}
		}
		b.WriteString("</interface-information>")
	default:
		return "", false
	}
	return b.String(), true
}

func (f *Fake) ifXML(p *Port) string {
	cfg := f.st.Cfg.Ifaces[p.Name]
	if cfg == nil {
		cfg = &IfCfg{}
	}
	admin, oper := "up", "down"
	if cfg.Disable {
		admin = "down"
	} else if p.LinkUp {
		oper = "up"
	}
	var b strings.Builder
	format := map[string]string{"up": "Enabled", "down": "Disabled"}[admin]
	b.WriteString("<physical-interface>\n" + t("name", p.Name) + `<admin-status junos:format="` + format + `">` + "\n" + admin + "\n</admin-status>\n" + t("oper-status", oper))
	if cfg.Description != "" {
		b.WriteString(t("description", cfg.Description))
	}
	b.WriteString(t("link-level-type", "Ethernet") + t("mtu", "1514") + t("speed", p.Speed) + t("duplex", p.Duplex))
	b.WriteString(t("if-auto-negotiation", map[bool]string{true: "enabled", false: "disabled"}[p.Autoneg]))
	if p.Media != "" {
		b.WriteString(t("if-media-type", p.Media))
	}
	b.WriteString(t("current-physical-address", "02:00:00:00:10:"+fmt.Sprintf("%02x", len(p.Name))) + `<traffic-statistics junos:style="verbose">` + "\n" +
		t("input-bytes", strconv.FormatInt(p.RxBytes, 10)) + t("input-bps", strconv.FormatInt(p.RxBps, 10)) + t("output-bytes", strconv.FormatInt(p.TxBytes, 10)) + t("output-bps", strconv.FormatInt(p.TxBps, 10)) +
		t("input-packets", strconv.FormatInt(p.RxPackets, 10)) + t("input-pps", "0") + t("output-packets", strconv.FormatInt(p.TxPackets, 10)) + t("output-pps", "0") +
		"<ipv6-transit-statistics>\n" + t("input-bytes", "0") + t("output-bytes", "0") + "</ipv6-transit-statistics>\n</traffic-statistics>\n" +
		"<input-error-list>\n" + t("input-errors", strconv.FormatInt(p.RxErrors, 10)) + t("input-drops", strconv.FormatInt(p.RxDrops, 10)) + "</input-error-list>\n" +
		"<output-error-list>\n" + t("carrier-transitions", "1") + t("output-errors", strconv.FormatInt(p.TxErrors, 10)) + t("output-drops", strconv.FormatInt(p.TxDrops, 10)) + "</output-error-list>\n")
	if p.Autoneg && oper == "up" && p.LocalSpeed == "" && p.PartnerSpeed == "" {
		// as the vJunos-switch 24.4R2 answers
		b.WriteString("<ethernet-autonegotiation>\n" + t("autonegotiation-status", "incomplete") + "</ethernet-autonegotiation>\n")
	} else if p.Autoneg && oper == "up" {
		b.WriteString("<ethernet-autonegotiation>\n" + t("autonegotiation-status", "complete") + t("link-partner-status", "OK") + t("link-partner-duplexity", "full-duplex") + t("link-partner-speed", p.PartnerSpeed) +
			"<local-info>\n" + t("local-flow-control", "Symmetric") + t("local-link-speed", p.LocalSpeed) + t("local-link-duplexity", "full-duplex") + "</local-info>\n</ethernet-autonegotiation>\n")
	}
	b.WriteString("<logical-interface>\n" + t("name", p.Name+".0"))
	if cfg.AE != "" {
		b.WriteString("<address-family>\n" + t("address-family-name", "aenet") + t("ae-bundle-name", cfg.AE+".0") + "</address-family>\n")
	} else if cfg.switching() {
		b.WriteString("<address-family>\n" + t("address-family-name", "eth-switch") + "</address-family>\n")
	}
	b.WriteString("</logical-interface>\n</physical-interface>\n")
	return b.String()
}

func (f *Fake) aeXML(ae string) string {
	var b strings.Builder
	b.WriteString("<physical-interface>\n" + t("name", ae) + `<admin-status junos:format="Enabled">` + "\nup\n</admin-status>\n" + t("oper-status", "up") + t("speed", "2Gbps") +
		"<logical-interface>\n" + t("name", ae+".0") + "<lag-traffic-statistics>\n")
	for _, p := range f.st.Ports {
		if c := f.st.Cfg.Ifaces[p.Name]; c != nil && c.AE == ae {
			b.WriteString("<lag-link>\n" + t("name", p.Name+".0") + t("input-packets", "0") + "</lag-link>\n")
		}
	}
	b.WriteString("</lag-traffic-statistics>\n<address-family>\n" + t("address-family-name", "eth-switch") + "</address-family>\n</logical-interface>\n</physical-interface>\n")
	return b.String()
}

// membership is one interface's place in one VLAN, derived from the
// configuration as the device does.
type membership struct{ iface, tagness, mode string }

func (f *Fake) vlanMembers(name string, id int) []membership {
	var out []membership
	var names []string
	for n := range f.st.Cfg.Ifaces {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c := f.st.Cfg.Ifaces[n]
		if !c.switching() {
			continue
		}
		in := false
		for _, m := range c.Members {
			in = in || m == name || m == strconv.Itoa(id)
		}
		switch {
		case c.Mode != "trunk" && in:
			out = append(out, membership{n, "untagged", "access"})
		case c.Mode == "trunk" && c.Native == id:
			out = append(out, membership{n, "untagged", "trunk"})
		case c.Mode == "trunk" && in:
			out = append(out, membership{n, "tagged", "trunk"})
		}
	}
	return out
}

func (f *Fake) vlanNames() []string {
	var names []string
	for n := range f.st.Cfg.VLANs {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return f.st.Cfg.VLANs[names[i]] < f.st.Cfg.VLANs[names[j]] })
	return names
}

func (f *Fake) vlanXML(req el) string {
	_, extensive := req.kid("extensive")
	up := map[string]bool{}
	for _, p := range f.st.Ports {
		up[p.Name] = p.LinkUp
	}
	var b strings.Builder
	if f.st.ELS {
		b.WriteString(`<l2ng-l2ald-vlan-instance-information junos:style="extensive">` + "\n")
		for _, name := range f.vlanNames() {
			id := f.st.Cfg.VLANs[name]
			b.WriteString("<l2ng-l2ald-vlan-instance-group>\n" + t("l2ng-l2rtb-name", "default-switch") + t("l2ng-l2rtb-vlan-name", name) + t("l2ng-l2rtb-vlan-tag", strconv.Itoa(id)))
			for _, m := range f.vlanMembers(name, id) {
				iface := m.iface + ".0"
				if up[m.iface] {
					iface += "*"
				}
				b.WriteString("<l2ng-l2rtb-vlan-member>\n" + t("l2ng-l2rtb-vlan-member-interface", iface))
				if extensive {
					b.WriteString(t("l2ng-l2rtb-vlan-member-tagness", m.tagness) + t("l2ng-l2rtb-vlan-member-interface-mode", m.mode))
				}
				b.WriteString("</l2ng-l2rtb-vlan-member>\n")
			}
			b.WriteString("</l2ng-l2ald-vlan-instance-group>\n")
		}
		b.WriteString("</l2ng-l2ald-vlan-instance-information>")
		return b.String()
	}
	b.WriteString(`<vlan-information junos:style="extensive">` + "\n")
	for _, name := range f.vlanNames() {
		id := f.st.Cfg.VLANs[name]
		b.WriteString("<vlan>\n" + t("vlan-name", name) + t("vlan-status", "Enabled") + t("vlan-owner", "static") + t("vlan-tag", strconv.Itoa(id)) + "<vlan-detail>\n<vlan-member-list>\n")
		for _, m := range f.vlanMembers(name, id) {
			b.WriteString("<vlan-member>\n" + t("vlan-member-interface", m.iface+".0") + t("vlan-member-tagness", m.tagness) + t("vlan-member-port-mode", m.mode) + "</vlan-member>\n")
		}
		b.WriteString("</vlan-member-list>\n</vlan-detail>\n</vlan>\n")
	}
	b.WriteString("</vlan-information>")
	return b.String()
}

func (f *Fake) macXML() string {
	var b strings.Builder
	st := &f.st
	if !st.ELS {
		b.WriteString(`<ethernet-switching-table-information junos:style="brief">` + "\n<ethernet-switching-table>\n" + t("mac-table-count", strconv.Itoa(len(st.MACs)+1)) +
			"<mac-table-entry>\n" + t("mac-vlan", "default") + t("mac-address", "*") + t("mac-type", "Flood") + t("mac-interface", "All-members") + "</mac-table-entry>\n")
		for _, m := range st.MACs {
			typ := "Learn"
			if m.Static {
				typ = "Static"
			}
			b.WriteString("<mac-table-entry>\n" + t("mac-vlan", m.VLAN) + t("mac-address", m.MAC) + t("mac-type", typ) + `<mac-age junos:seconds="0">0</mac-age>` + "\n<mac-interfaces-list>\n" + t("mac-interfaces", m.Interface) + "</mac-interfaces-list>\n</mac-table-entry>\n")
		}
		b.WriteString("</ethernet-switching-table>\n</ethernet-switching-table-information>")
		return b.String()
	}
	b.WriteString("<l2ng-l2ald-rtb-macdb>\n")
	flags := func(m MAC) string {
		if m.Static {
			return "S"
		}
		return "D"
	}
	if st.BriefMAC {
		// as the vJunos-switch 24.4R2 answers: one group for every VLAN,
		// carrying the id of the first entry's VLAN
		if len(st.MACs) > 0 {
			b.WriteString(`<l2ng-l2ald-mac-entry-vlan junos:style="brief-rtb">` + "\n" + t("mac-count-global", strconv.Itoa(len(st.MACs))) + t("l2ng-l2-mac-routing-instance", "default-switch") + t("l2ng-l2-vlan-id", strconv.Itoa(st.Cfg.VLANs[st.MACs[0].VLAN])))
			for _, m := range st.MACs {
				b.WriteString("<l2ng-mac-entry>\n" + t("l2ng-l2-mac-vlan-name", m.VLAN) + t("l2ng-l2-mac-address", m.MAC) + t("l2ng-l2-mac-flags", flags(m)) + t("l2ng-l2-mac-age", "-") + t("l2ng-l2-mac-logical-interface", m.Interface) + "</l2ng-mac-entry>\n")
			}
			b.WriteString("</l2ng-l2ald-mac-entry-vlan>\n")
		}
	} else {
		for _, m := range st.MACs {
			b.WriteString(`<l2ng-l2ald-mac-entry-vlan junos:style="extensive">` + "\n" + t("l2ng-l2-mac-address", m.MAC) + t("l2ng-l2-mac-routing-instance", "default-switch") + t("l2ng-l2-vlan-id", strconv.Itoa(st.Cfg.VLANs[m.VLAN])) +
				t("l2ng-l2-mac-vlan-name", m.VLAN) + t("l2ng-l2-mac-logical-interface", m.Interface) + t("l2ng-l2-mac-flags", flags(m)) + "</l2ng-l2ald-mac-entry-vlan>\n")
		}
	}
	b.WriteString("</l2ng-l2ald-rtb-macdb>")
	return b.String()
}

var (
	reOuter   = regexp.MustCompile(`(?s)^\s*<rpc-reply[^>]*>(.*)</rpc-reply>\s*$`)
	reCLI     = regexp.MustCompile(`(?s)<cli>.*?</cli>`)
	reXNM     = regexp.MustCompile(`(?s)<xnm:(error|warning)[^>]*>.*?<message>(.*?)</message>.*?</xnm:(?:error|warning)>`)
	reComment = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// recorded turns the output of "show ... | display xml" into the body of a
// NETCONF reply: the outer <rpc-reply> and the <cli> banner go, and the
// command line's <xnm:error> / <xnm:warning> becomes the <rpc-error> a NETCONF
// session gets instead (seen for the warning; assumed for the error).
func recorded(raw string) string {
	raw = reComment.ReplaceAllString(raw, "")
	if m := reOuter.FindStringSubmatch(raw); m != nil {
		raw = m[1]
	}
	raw = reCLI.ReplaceAllString(raw, "")
	raw = reXNM.ReplaceAllString(raw, "<rpc-error>\n<error-severity>$1</error-severity>\n<error-message>$2</error-message>\n</rpc-error>")
	return strings.TrimSpace(raw)
}

// LoadReplies reads recorded replies from a directory: a file "<request>.xml"
// answers that request, "<request>.<interface with - for />.xml" answers it
// for that interface.
func LoadReplies(tb testing.TB, dir string) map[string]string {
	tb.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		tb.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "get-") || !strings.HasSuffix(name, ".xml") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			tb.Fatal(err)
		}
		key := strings.TrimSuffix(name, ".xml")
		if rpc, iface, ok := strings.Cut(key, "."); ok {
			// ge-0-0-5 -> ge-0/0/5
			kind, rest, _ := strings.Cut(iface, "-")
			key = rpc + ":" + kind + "-" + strings.ReplaceAll(rest, "-", "/")
		}
		out[key] = string(b)
	}
	return out
}
