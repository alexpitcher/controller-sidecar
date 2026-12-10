package nokia

// The device in these tests is a FAKE. It is built from the key names and
// behaviours in the report of one read-only run on a Beacon 3.1 (docs/32) and
// from community descriptions of the login (docs/28); it is not a capture of a
// real device, and passing these tests says nothing about a real one.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/nokia/nokiatest"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

func testClient(t *testing.T, f *nokiatest.Beacon, pass string) *Client {
	t.Helper()
	c, err := NewClient(Options{BaseURL: f.URL(), Username: nokiatest.AdminUser, Password: pass})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func testReader(t *testing.T, f *nokiatest.Beacon) *Reader {
	return &Reader{Client: testClient(t, f, nokiatest.AdminPass)}
}

func TestConformance(t *testing.T) {
	conformance.RunAP(t, func(t *testing.T) connector.APReader { return testReader(t, nokiatest.New(t)) })
}

func TestIdentify(t *testing.T) {
	r := testReader(t, nokiatest.New(t))
	id, err := r.Identify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id.Model != "Nokia WiFi Beacon 3.1" || strings.Join(id.Bands, ",") != "2.4,5" {
		t.Fatalf("identity %+v", id)
	}
}

func TestSnapshotOfTheBeaconTheReaderTalksTo(t *testing.T) {
	f := nokiatest.New(t)
	r := testReader(t, f)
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
		snap.WLANs[0].BSSIDs["2.4"] != nokiatest.BSSID24 || snap.WLANs[0].BSSIDs["5"] != nokiatest.BSSID5 {
		t.Errorf("networks: %+v", snap.WLANs)
	}
	if len(snap.Clients) != 3 {
		t.Fatalf("clients: %+v", snap.Clients)
	}
	c := snap.Clients[0]
	rssi, ok := c.RSSI.Get()
	if c.MAC != nokiatest.Client24 || c.Band != "2.4" || c.BSSID != nokiatest.BSSID24 || c.SSID != "SSID_1" || !ok || rssi != -61 || !c.LastSeen.Equal(now.Add(-3*time.Second)) {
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
	r := testReader(t, nokiatest.New(t))
	r.Names = true
	snap, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c := snap.Clients[1]
	if c.MAC != nokiatest.Client5 || c.IP != "192.168.0.12" || c.Hostname != "host-1" || snap.Name != "beacon-1" {
		t.Errorf("client %+v, name %q", c, snap.Name)
	}
}

func TestAnotherBeaconOfTheMesh(t *testing.T) {
	r := testReader(t, nokiatest.New(t))
	r.APMAC = strings.ToUpper(strings.ReplaceAll(nokiatest.SatMAC, ":", "-"))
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
	f := nokiatest.New(t)
	r := testReader(t, f)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Client.Get(ctx, nokiatest.PathEndsSession, new(any)); err == nil {
		t.Error("the client must refuse to request the path that Ends the session")
	}
	if err := r.Client.Get(ctx, "/lan_status_web_app.cgi?del", new(any)); err == nil {
		t.Error("the client must refuse a path outside its list")
	}
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	logins, hits := f.Seen()
	if logins != 1 || r.Client.Logins() != 1 {
		t.Errorf("%d logins for three polls, want 1", logins)
	}
	for _, h := range hits {
		if strings.Contains(h, nokiatest.PathEndsSession) || strings.Contains(h, "?del") {
			t.Errorf("request sent that must never be: %s", h)
		}
	}
	if hits[len(hits)-1] != "GET "+pathLogout {
		t.Errorf("Close must log out with a GET, last request was %s", hits[len(hits)-1])
	}
}

func TestAnEndedSessionIsALoginNotAnError(t *testing.T) {
	f := nokiatest.New(t)
	r := testReader(t, f)
	ctx := context.Background()
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	f.Expire() // idle timeout, or the owner logged in to the web interface
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatalf("a poll after the session ended must log in again and succeed: %v", err)
	}
	if logins, _ := f.Seen(); logins != 2 {
		t.Errorf("%d logins, want 2", logins)
	}
}

func TestARequestThatEndsTheSessionIsNotSentOnEveryPoll(t *testing.T) {
	f := nokiatest.New(t)
	f.SetEnds(pathWLAN5, true)
	r := testReader(t, f)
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
	logins, hits := f.Seen()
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
	f.SetEnds(pathWLAN5, false)
	if _, err := r.Fetch(ctx); err != nil {
		t.Errorf("after the pause the read is tried again: %v", err)
	}
}

func TestStrayCommasFromTheDeviceAreRepaired(t *testing.T) {
	f := nokiatest.New(t)
	f.StrayCommas = true
	if snap, err := testReader(t, f).Fetch(context.Background()); err != nil || len(snap.Radios) != 2 {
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

	f := nokiatest.New(t)
	r := testReader(t, f)
	r.Names = true
	keep(r.Fetch(ctx))
	keep(r.Identify(ctx))

	f.BrokenWLAN = true // a reply that cannot be parsed and holds the password
	snap, err := r.Fetch(ctx)
	if err == nil {
		t.Error("wireless settings that are not JSON must fail the poll")
	}
	keep(snap, err)

	f.SetEnds(pathTopology, true)
	keep(r.Fetch(ctx))
	keep(nil, r.Close(ctx))

	bad := &Reader{Client: testClient(t, f, "not the "+nokiatest.AdminPass)}
	_, err = bad.Fetch(ctx)
	if err == nil {
		t.Error("a wrong password must fail")
	}
	keep(nil, err)
	if bad.Client.Logins() != 0 {
		t.Error("a refused login is not a login")
	}

	down := nokiatest.New(t)
	gone := testReader(t, down)
	down.Close()
	_, err = gone.Fetch(ctx)
	keep(nil, err)

	outputs = append(outputs, logs.String())
	for _, out := range outputs {
		for _, secret := range []string{nokiatest.WiFiPass, "PreSharedKey", "radiusPassword", nokiatest.AdminPass, encodeURIComponent(nokiatest.AdminPass), "session1", "tok"} {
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
	f := nokiatest.New(t)
	c := testClient(t, f, nokiatest.AdminPass)
	_, err := c.http.Post(f.URL()+"/wlan_config_web_app.cgi?setwifi", "application/x-www-form-urlencoded", strings.NewReader("x=1"))
	if !errors.Is(err, safety.ErrMutationBlocked) {
		t.Errorf("a POST to a settings path must be blocked by the transport, got %v", err)
	}
	if _, hits := f.Seen(); len(hits) != 0 {
		t.Errorf("the blocked request reached the device: %v", hits)
	}
}

func TestMACFromID(t *testing.T) {
	for id, want := range map[string]string{
		nokiatest.LEID("02:00:00:00:00:01"): "02:00:00:00:00:01",
		nokiatest.LEID("0a:1b:2c:3d:4e:5f"): "0a:1b:2c:3d:4e:5f",
		"0A-1B-2C-3D-4E-5F":                 "0a:1b:2c:3d:4e:5f",
		"0":                                 "",
		"root":                              "",
		"999999999999999999":                "",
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

// The specification's test vector, and one made with OpenSSL 4.1.0:
// openssl passwd -5 -salt examplesalt 'pass word/+'.
func TestSHA256Crypt(t *testing.T) {
	for _, tc := range []struct{ pass, salt, want string }{
		{"Hello world!", "$5$saltstring", "$5$saltstring$5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5"},
		{"Hello world!", "saltstring", "$5$saltstring$5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5"},
		{"pass word/+", "examplesalt", "$5$examplesalt$AsRkhN2YORhxwaNnx6pMI6S1WqK2dpzE5e4IHyGIyJ6"},
	} {
		got, err := sha256Crypt(tc.pass, tc.salt)
		if err != nil || got != tc.want {
			t.Errorf("%q %q: %q %v, want %q", tc.pass, tc.salt, got, err, tc.want)
		}
	}
	if long, _ := sha256Crypt("x", "0123456789abcdefXYZ"); !strings.HasPrefix(long, "$5$0123456789abcdef$") {
		t.Errorf("a salt is cut to 16 characters: %s", long)
	}
	for _, bad := range []string{"", "$5$", "rounds=10000$salt"} {
		if _, err := sha256Crypt("x", bad); err == nil {
			t.Errorf("salt %q must be refused", bad)
		}
	}
}

func TestHashedPasswordForm(t *testing.T) {
	ctx := context.Background()
	hashed, _ := sha256Crypt(nokiatest.AdminPass, "examplesalt")

	// a device that offers a salt gets the hash, without being told to
	f := nokiatest.New(t)
	f.Salt, f.HashedResponse = "examplesalt", hashed
	if _, err := testReader(t, f).Fetch(ctx); err != nil {
		t.Fatalf("hashed form chosen from the challenge: %v", err)
	}

	// told to send the password itself, the same device refuses, and the
	// reader does not try the other form
	c, err := NewClient(Options{BaseURL: f.URL(), Username: nokiatest.AdminUser, Password: nokiatest.AdminPass, PasswordForm: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	before, hitsBefore := f.Seen()
	if _, err := (&Reader{Client: c}).Fetch(ctx); err == nil {
		t.Error("the wrong form must fail")
	}
	after, hits := f.Seen()
	if after != before || len(hits)-len(hitsBefore) != 2 {
		t.Errorf("a refused login must not be retried in the other form: requests %v", hits[len(hitsBefore):])
	}

	// told to hash for a device that offers no salt: nothing but the challenge is sent
	plain := nokiatest.New(t)
	c, _ = NewClient(Options{BaseURL: plain.URL(), Username: nokiatest.AdminUser, Password: nokiatest.AdminPass, PasswordForm: "hashed"})
	if _, err := (&Reader{Client: c}).Fetch(ctx); err == nil {
		t.Error("hashed form without a salt must fail")
	}
	if _, hits := plain.Seen(); len(hits) != 1 {
		t.Errorf("only the challenge may have been requested: %v", hits)
	}
	if _, err := NewClient(Options{BaseURL: plain.URL(), Username: "a", Password: "b", PasswordForm: "md5"}); err == nil {
		t.Error("an unknown password_form must be refused")
	}
}
