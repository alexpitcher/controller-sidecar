package nokia

// The device in these tests is a FAKE. It is built from the key names and
// behaviours in the report of one read-only run on a Beacon 3.1 (docs/32) and
// from community descriptions of the login (docs/28); it is not a capture of a
// real device, and passing these tests says nothing about a real one.

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

const (
	adminUser = "admin"
	adminPass = "adm1n pass/word+&=%" // exercises encodeURIComponent
	wifiPass  = "wifi-SENTINEL-do-not-leak"

	pathEndsSession = "/device_home_nw_client_status_web_app.cgi"

	rootMAC, satMAC   = "02:00:00:00:00:01", "02:00:00:00:00:02"
	rootSerial        = "SERIAL_1"
	bssid24, bssid5   = "02:00:00:00:01:24", "02:00:00:00:01:05"
	client24, client5 = "02:00:00:00:02:01", "02:00:00:00:02:02"
)

var (
	keyOnce sync.Once
	testKey *rsa.PrivateKey
)

func deviceKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		var err error
		if testKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			t.Fatal(err)
		}
	})
	return testKey
}

// leID writes a MAC the way the device keys its access points.
func leID(mac string) string {
	var n uint64
	for i, p := range strings.Split(mac, ":") {
		var b uint64
		fmt.Sscanf(p, "%02x", &b)
		n |= b << (8 * i)
	}
	return fmt.Sprint(n)
}

type fakeBeacon struct {
	t   *testing.T
	srv *httptest.Server

	mu          sync.Mutex
	sid         string // the one valid session; "" = none
	nonce       string
	logins      int
	hits        []string
	strayCommas bool            // send the topology with the stray commas the device is reported to emit
	brokenWLAN  bool            // send wireless settings that are not JSON at all
	ends        map[string]bool // extra paths that end the session
}

func newFake(t *testing.T) *fakeBeacon {
	f := &fakeBeacon{t: t, ends: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeBeacon) expire() { f.mu.Lock(); f.sid = ""; f.mu.Unlock() }

func (f *fakeBeacon) seen() (logins int, hits []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logins, append([]string(nil), f.hits...)
}

func unesc(s string) string { return strings.NewReplacer("-", "+", "_", "/", ".", "=").Replace(s) }

func (f *fakeBeacon) endSession(w http.ResponseWriter) {
	f.sid = ""
	w.Header().Add("Set-Cookie", "sid=deleted; expires=Thu, 01 Jan 1970 00:00:00 GMT; Max-Age=0; path=/")
	w.Header().Set("Location", "/")
	w.WriteHeader(http.StatusFound)
}

func (f *fakeBeacon) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	uri := r.URL.RequestURI()
	f.hits = append(f.hits, r.Method+" "+uri)
	body, _ := io.ReadAll(r.Body)

	if r.Method == http.MethodPost {
		switch uri {
		case pathNonce:
			form, _ := url.ParseQuery(string(body))
			if form.Get("userName") != adminUser {
				json.NewEncoder(w).Encode(map[string]any{"result": 1})
				return
			}
			raw := make([]byte, 18)
			rand.Read(raw)
			f.nonce = base64.StdEncoding.EncodeToString(raw)
			der, _ := x509.MarshalPKIXPublicKey(&deviceKey(f.t).PublicKey)
			json.NewEncoder(w).Encode(map[string]any{
				"nonce": f.nonce, "randomKey": "rk+1/2=",
				"pubkey": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
			})
		case pathLogin:
			if !f.goodLogin(string(body)) {
				json.NewEncoder(w).Encode(map[string]any{"result": 1})
				return
			}
			f.logins++
			f.sid = fmt.Sprintf("session%d", f.logins)
			w.Header().Add("Set-Cookie", "sid="+f.sid+"; path=/; HttpOnly")
			w.Header().Add("Set-Cookie", "lsid=l"+f.sid+"; path=/")
			w.WriteHeader(299)
			json.NewEncoder(w).Encode(map[string]any{"result": 0, "sid": f.sid, "token": "tok", "ModifyPassword": "a long string, not a flag", "is_ctc_admin": 0})
		default:
			f.t.Errorf("the reader sent a POST it must never send: %s", uri)
			w.WriteHeader(http.StatusTeapot)
		}
		return
	}

	ck, _ := r.Cookie("sid")
	if f.sid == "" || ck == nil || ck.Value != f.sid {
		f.endSession(w)
		return
	}
	if uri == pathEndsSession || f.ends[uri] {
		f.endSession(w)
		return
	}
	var v any
	switch uri {
	case pathLogout:
		f.sid = ""
		return
	case pathDevice:
		v = map[string]any{"device_cfg": []any{map[string]any{
			"ModelName": "Nokia WiFi Beacon 3.1", "SerialNumber": rootSerial, "HardwareVersion": "HW", "SoftwareVersion": "SW", "UpTime": 4242,
		}}}
	case pathWLAN24, pathWLAN5:
		if f.brokenWLAN {
			fmt.Fprintf(w, `{"wlan_config_glb": [{"psks": [{"PreSharedKey": %q}], oops`, wifiPass)
			return
		}
		net := func(ch int, cur string, enable int) map[string]any {
			return map[string]any{
				"SSID": "SSID_1", "Enable": enable, "Channel": ch, "AutoChannelEnable": 1,
				"X_ASB_COM_OperatingChannelBandwidth": "Auto", "X_ASB_COM_CurrentOperatingChannelBandwidth": cur,
				"TransmitPower": 100, "X_ASB_COM_Powerlevel": 100,
				"psks":           []any{map[string]any{"PreSharedKey": wifiPass}},
				"radiusPassword": wifiPass,
			}
		}
		if uri == pathWLAN24 {
			v = map[string]any{"wlan_config_glb": []any{net(1, "40MHz", 0), net(6, "20MHz", 1)}, "wlan_list": []any{map[string]any{"PreSharedKey": wifiPass}}}
		} else {
			v = map[string]any{"wlan_config_glb11ac": []any{net(44, "80MHz", 1)}}
		}
	case pathTopology:
		cl := func(ip string, rssi any) map[string]any {
			return map[string]any{"ip-address": ip, "state": "associated", "sensing-data": map[string]any{"rssi-dbm": rssi, "seconds-since-seen": 3}}
		}
		root := map[string]any{
			"hw-model": "Nokia WiFi Beacon 3.1", "hostname": "beacon-1", "serial-num": rootSerial, "uptime-sec": 4242, "online": true,
			"radios": []any{
				map[string]any{"medium": "wifi-5", "ssids": []any{
					map[string]any{"ssid": "SSID_1", "bssid": bssid5, "clients": map[string]any{client5: cl("192.168.0.12", -48)}},
					map[string]any{"ssid": "", "bssid": "02:00:00:00:01:99"}, // a hidden backhaul network
				}},
				map[string]any{"medium": "wifi-24", "ssids": []any{
					// rssi as a string, and a zero for a client with no reading
					map[string]any{"ssid": "SSID_1", "bssid": bssid24, "clients": []any{map[string]any{client24: cl("192.168.0.11", "-61")}, map[string]any{"02:00:00:00:02:03": cl("192.168.0.13", 0)}}},
				}},
				map[string]any{"medium": "wifi-60"},
			},
		}
		sat := map[string]any{
			"hw-model": "Nokia WiFi Beacon 2", "hostname": "beacon-2", "serial-num": "SERIAL_2", "online": 1,
			"radios": []any{map[string]any{"medium": "wifi-24", "channel": 11, "ssids": []any{map[string]any{"ssid": "SSID_1", "bssid": "02:00:00:00:03:24"}}}},
		}
		v = map[string]any{"aps": []any{map[string]any{leID(rootMAC): root}, map[string]any{leID(satMAC): sat}}}
		if f.strayCommas {
			b, _ := json.Marshal(v)
			s := strings.Replace(string(b), `{"aps":[`, `{"aps":[,`, 1)
			s = strings.TrimSuffix(s, "]}") + ",]}"
			io.WriteString(w, s)
			return
		}
	case pathDevices:
		v = map[string]any{"device_cfg": []any{map[string]any{"HostName": "host-1", "MACAddress": strings.ToUpper(client5), "Active": 1}}}
	default:
		f.t.Errorf("the reader asked for a path outside its list: %s", uri)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	json.NewEncoder(w).Encode(v)
}

// goodLogin opens the envelope the way the device must and checks every field
// the web application is described as sending.
func (f *fakeBeacon) goodLogin(body string) bool {
	form := map[string]string{}
	for _, kv := range strings.Split(body, "&") {
		k, v, _ := strings.Cut(kv, "=")
		form[k] = v
	}
	wrapped, err1 := base64.StdEncoding.DecodeString(unesc(form["ck"]))
	ct, err2 := base64.StdEncoding.DecodeString(unesc(form["ct"]))
	if form["encrypted"] != "1" || err1 != nil || err2 != nil || len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return false
	}
	kv, err := rsa.DecryptPKCS1v15(nil, deviceKey(f.t), wrapped)
	if err != nil {
		return false
	}
	k64, v64, _ := strings.Cut(string(kv), " ")
	key, _ := base64.StdEncoding.DecodeString(k64)
	iv, _ := base64.StdEncoding.DecodeString(v64)
	blk, err := aes.NewCipher(key)
	if err != nil || len(iv) != aes.BlockSize {
		return false
	}
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(ct, ct)
	plain := string(ct[:len(ct)-int(ct[len(ct)-1])])
	got := map[string]string{}
	for _, kv := range strings.Split(plain, "&") {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	pw, err := url.PathUnescape(got["response"])
	return err == nil && pw == adminPass && !strings.ContainsAny(got["response"], " /+&=") &&
		got["userhash"] == adminUser && got["RandomKeyhash"] == "rk+1/2=" &&
		unesc(got["nonce"]) == f.nonce && unesc(got["enckey"]) == k64 && unesc(got["enciv"]) == v64 &&
		got["nohash"] == "1" && got["hPassword"] == "undefined"
}

func (f *fakeBeacon) client(t *testing.T, pass string) *Client {
	t.Helper()
	c, err := NewClient(Options{BaseURL: f.srv.URL, Username: adminUser, Password: pass})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *fakeBeacon) reader(t *testing.T) *Reader {
	return &Reader{Client: f.client(t, adminPass)}
}

func TestConformance(t *testing.T) {
	conformance.RunAP(t, func(t *testing.T) connector.APReader { return newFake(t).reader(t) })
}

func TestIdentify(t *testing.T) {
	r := newFake(t).reader(t)
	id, err := r.Identify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id.Model != "Nokia WiFi Beacon 3.1" || strings.Join(id.Bands, ",") != "2.4,5" {
		t.Fatalf("identity %+v", id)
	}
}

func TestSnapshotOfTheBeaconTheReaderTalksTo(t *testing.T) {
	f := newFake(t)
	r := f.reader(t)
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	r.Now = func() time.Time { return now }
	snap, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Radios) != 2 {
		t.Fatalf("radios: %+v", snap.Radios)
	}
	want := []struct {
		band      string
		ch, width int
		clients   int
	}{{"2.4", 6, 20, 2}, {"5", 44, 80, 1}}
	for i, w := range want {
		rd := snap.Radios[i]
		ch, _ := rd.Channel.Get()
		width, _ := rd.WidthMHz.Get()
		n, _ := rd.NumClients.Get()
		if rd.Band != w.band || ch != w.ch || width != w.width || n != w.clients {
			t.Errorf("radio %d: band %s channel %d width %d clients %d, want %+v", i, rd.Band, ch, width, n, w)
		}
		if rd.TxPowerDBm.Known() {
			t.Errorf("radio %s: transmit power must stay unavailable while its unit is unknown", rd.Band)
		}
	}
	if len(snap.Warnings) != 1 || !strings.Contains(snap.Warnings[0], "radio 2") {
		t.Errorf("the radio on an unknown band must be reported in Warnings: %v", snap.Warnings)
	}
	if up, ok := snap.UptimeSec.Get(); !ok || up != 4242 {
		t.Errorf("uptime %v %v", up, ok)
	}
	if on, ok := snap.Connected.Get(); !ok || !on {
		t.Errorf("connected %v %v", on, ok)
	}
	if len(snap.WLANs) != 1 || snap.WLANs[0].SSID != "SSID_1" || strings.Join(snap.WLANs[0].Bands, ",") != "2.4,5" ||
		snap.WLANs[0].BSSIDs["2.4"] != bssid24 || snap.WLANs[0].BSSIDs["5"] != bssid5 {
		t.Errorf("networks: %+v", snap.WLANs)
	}
	if len(snap.Clients) != 3 {
		t.Fatalf("clients: %+v", snap.Clients)
	}
	c := snap.Clients[0]
	rssi, ok := c.RSSI.Get()
	if c.MAC != client24 || c.Band != "2.4" || c.BSSID != bssid24 || c.SSID != "SSID_1" || !ok || rssi != -61 || !c.LastSeen.Equal(now.Add(-3*time.Second)) {
		t.Errorf("2.4 GHz client: %+v", c)
	}
	if snap.Clients[2].RSSI.Known() {
		t.Errorf("a signal of zero is no reading and must stay unavailable: %+v", snap.Clients[2])
	}
	for _, c := range snap.Clients {
		if c.IP != "" || c.Hostname != "" {
			t.Errorf("names and addresses are opt-in: %+v", c)
		}
	}
	if snap.Name != "" {
		t.Errorf("the Beacon's name is opt-in: %q", snap.Name)
	}
}

func TestNamesAreOptIn(t *testing.T) {
	r := newFake(t).reader(t)
	r.Names = true
	snap, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c := snap.Clients[1]
	if c.MAC != client5 || c.IP != "192.168.0.12" || c.Hostname != "host-1" || snap.Name != "beacon-1" {
		t.Errorf("client %+v, name %q", c, snap.Name)
	}
}

func TestAnotherBeaconOfTheMesh(t *testing.T) {
	r := newFake(t).reader(t)
	r.APMAC = strings.ToUpper(strings.ReplaceAll(satMAC, ":", "-"))
	id, err := r.Identify(context.Background())
	if err != nil || id.Model != "Nokia WiFi Beacon 2" || strings.Join(id.Bands, ",") != "2.4" {
		t.Fatalf("identity %+v, %v", id, err)
	}
	snap, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := snap.Radios[0].Channel.Get()
	if len(snap.Radios) != 1 || ch != 11 || snap.Radios[0].WidthMHz.Known() {
		t.Errorf("a satellite's channel comes from the topology and its width is unavailable: %+v", snap.Radios)
	}
	if len(snap.Warnings) == 0 {
		t.Error("reporting a Beacon other than the one connected to must be said in Warnings")
	}
	r.APMAC = "02:00:00:00:00:77"
	if _, err := r.Fetch(context.Background()); err == nil {
		t.Error("an ap_mac that is not in the mesh must be an error")
	}
}

func TestOneLoginForManyReadsAndTheSessionEndingPathIsNeverRequested(t *testing.T) {
	f := newFake(t)
	r := f.reader(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Client.Get(ctx, pathEndsSession, new(any)); err == nil {
		t.Error("the client must refuse to request the path that ends the session")
	}
	if err := r.Client.Get(ctx, "/lan_status_web_app.cgi?del", new(any)); err == nil {
		t.Error("the client must refuse a path outside its list")
	}
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	logins, hits := f.seen()
	if logins != 1 || r.Client.Logins() != 1 {
		t.Errorf("%d logins for three polls, want 1", logins)
	}
	for _, h := range hits {
		if strings.Contains(h, pathEndsSession) || strings.Contains(h, "?del") {
			t.Errorf("request sent that must never be: %s", h)
		}
	}
	if hits[len(hits)-1] != "GET "+pathLogout {
		t.Errorf("Close must log out with a GET, last request was %s", hits[len(hits)-1])
	}
}

func TestAnEndedSessionIsALoginNotAnError(t *testing.T) {
	f := newFake(t)
	r := f.reader(t)
	ctx := context.Background()
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	f.expire() // idle timeout, or the owner logged in to the web interface
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatalf("a poll after the session ended must log in again and succeed: %v", err)
	}
	if logins, _ := f.seen(); logins != 2 {
		t.Errorf("%d logins, want 2", logins)
	}
}

func TestARequestThatEndsTheSessionIsNotSentOnEveryPoll(t *testing.T) {
	f := newFake(t)
	f.ends[pathWLAN5] = true
	r := f.reader(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		_, err := r.Fetch(ctx)
		if err == nil {
			t.Fatal("a poll that cannot read the wireless settings is an error, not a partial snapshot")
		}
		if i == 0 && !errors.Is(err, ErrSessionEnded) {
			t.Errorf("first failure: %v", err)
		}
	}
	logins, hits := f.seen()
	n := 0
	for _, h := range hits {
		if h == "GET "+pathWLAN5 {
			n++
		}
	}
	if n != 2 || logins != 3 {
		t.Errorf("the session-ending request was sent %d times with %d logins over four polls; want 2 and 3 (then left alone)", n, logins)
	}
	// once the pause is over it is tried again
	r.Client.now = func() time.Time { return time.Now().Add(refuseFor + time.Minute) }
	f.mu.Lock()
	delete(f.ends, pathWLAN5)
	f.mu.Unlock()
	if _, err := r.Fetch(ctx); err != nil {
		t.Errorf("after the pause the read is tried again: %v", err)
	}
}

func TestStrayCommasFromTheDeviceAreRepaired(t *testing.T) {
	f := newFake(t)
	f.strayCommas = true
	if snap, err := f.reader(t).Fetch(context.Background()); err != nil || len(snap.Radios) != 2 {
		t.Fatalf("%v %+v", err, snap.Radios)
	}
	for in, want := range map[string]string{
		`[,1,2]`:                 `[1,2]`,
		`{,"a":1,}`:              `{"a":1}`,
		`{"a":[1,2,],"b":{},}`:   `{"a":[1,2],"b":{}}`,
		`{"a":"x,]","b":",}"}`:   `{"a":"x,]","b":",}"}`,
		`{"a":"q\",]","b":[,1]}`: `{"a":"q\",]","b":[1]}`,
		`[1, ,2]`:                `[1, 2]`,
	} {
		if got := string(dropStrayCommas([]byte(in))); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

// The Wi-Fi password is in the wireless settings as readable text. Neither the
// key nor the value may reach a snapshot, an error or a log line; nor may the
// admin password.
func TestPasswordsNeverLeaveTheParser(t *testing.T) {
	var logs bytes.Buffer
	oldOut, oldSlog := log.Writer(), slog.Default()
	log.SetOutput(&logs)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer func() { log.SetOutput(oldOut); slog.SetDefault(oldSlog) }()

	ctx := context.Background()
	var outputs []string
	keep := func(v any, err error) {
		if err != nil {
			outputs = append(outputs, err.Error(), fmt.Sprintf("%+v", err))
		}
		b, _ := json.Marshal(v)
		outputs = append(outputs, string(b), fmt.Sprintf("%+v", v))
	}

	f := newFake(t)
	r := f.reader(t)
	r.Names = true
	keep(r.Fetch(ctx))
	keep(r.Identify(ctx))

	f.brokenWLAN = true // a reply that cannot be parsed and holds the password
	snap, err := r.Fetch(ctx)
	if err == nil {
		t.Error("wireless settings that are not JSON must fail the poll")
	}
	keep(snap, err)

	f.ends[pathTopology] = true
	keep(r.Fetch(ctx))
	keep(nil, r.Close(ctx))

	bad := &Reader{Client: f.client(t, "not the "+adminPass)}
	_, err = bad.Fetch(ctx)
	if err == nil {
		t.Error("a wrong password must fail")
	}
	keep(nil, err)
	if bad.Client.Logins() != 0 {
		t.Error("a refused login is not a login")
	}

	down := newFake(t)
	gone := down.reader(t)
	down.srv.Close()
	_, err = gone.Fetch(ctx)
	keep(nil, err)

	outputs = append(outputs, logs.String())
	for _, out := range outputs {
		for _, secret := range []string{wifiPass, "PreSharedKey", "radiusPassword", adminPass, encodeURIComponent(adminPass), "session1", "tok"} {
			if strings.Contains(out, secret) {
				t.Errorf("%q reached an output: %.200s", secret, out)
			}
		}
	}
}

func TestOnlyTheTwoLoginRequestsMayBePosted(t *testing.T) {
	for _, tc := range []struct {
		method, target string
		ok             bool
	}{
		{"POST", "/login_web_app.cgi?nonce", true},
		{"POST", "/login_web_app.cgi", true},
		{"POST", "/login_web_app.cgi?out", false},
		{"POST", "/wlan_config_web_app.cgi?setwifi", false},
		{"POST", "/device_home_nw_client_status_web_app.cgi", false},
		{"POST", "/reboot_web_app.cgi", false},
		{"PUT", "/login_web_app.cgi", false},
	} {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		if got := SessionPOSTAllowed(req); got != tc.ok {
			t.Errorf("%s %s: allowed=%v, want %v", tc.method, tc.target, got, tc.ok)
		}
	}
	f := newFake(t)
	c := f.client(t, adminPass)
	_, err := c.http.Post(f.srv.URL+"/wlan_config_web_app.cgi?setwifi", "application/x-www-form-urlencoded", strings.NewReader("x=1"))
	if !errors.Is(err, safety.ErrMutationBlocked) {
		t.Errorf("a POST to a settings path must be blocked by the transport, got %v", err)
	}
	if _, hits := f.seen(); len(hits) != 0 {
		t.Errorf("the blocked request reached the device: %v", hits)
	}
}

func TestMACFromID(t *testing.T) {
	for id, want := range map[string]string{
		leID("02:00:00:00:00:01"): "02:00:00:00:00:01",
		leID("0a:1b:2c:3d:4e:5f"): "0a:1b:2c:3d:4e:5f",
		"0A-1B-2C-3D-4E-5F":       "0a:1b:2c:3d:4e:5f",
		"0":                       "",
		"root":                    "",
		"999999999999999999":      "",
	} {
		got, ok := macFromID(id)
		if got != want || ok != (want != "") {
			t.Errorf("%s: %q %v, want %q", id, got, ok, want)
		}
	}
}

func TestBaseURLMustBeHTTPS(t *testing.T) {
	for _, u := range []string{"http://192.0.2.1", "ftp://192.0.2.1", "https://user:pw@192.0.2.1", ""} {
		if _, err := NewClient(Options{BaseURL: u, Username: "a", Password: "b"}); err == nil {
			t.Errorf("%q must be refused", u)
		}
	}
	if _, err := NewClient(Options{BaseURL: "https://192.0.2.1", Username: "a", Password: "b", PinnedCertSHA256: strings.Repeat("ab", 32), CAFile: "x"}); err == nil {
		t.Error("a pin and a CA file together must be refused")
	}
	if _, err := NewClient(Options{BaseURL: "https://192.0.2.1", Username: "a", Password: "b", PinnedCertSHA256: strings.Repeat("ab", 32)}); err != nil {
		t.Errorf("a pinned https base URL must be accepted: %v", err)
	}
}
