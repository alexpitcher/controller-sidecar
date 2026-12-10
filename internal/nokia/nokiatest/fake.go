// Package nokiatest is a FAKE Nokia WiFi Beacon for tests. It is built from the
// key names and behaviours in the report of one read-only run on a Beacon 3.1
// (docs/32) and from community descriptions of the login (docs/28). It is not
// a capture of a real device, and a reader passing against it says nothing
// about a real one.
package nokiatest

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// The paths the fake serves, as the device is reported to.
const (
	PathLogout   = "/login_web_app.cgi?out"
	PathDevice   = "/device_status_web_app.cgi?getroot"
	PathWLAN24   = "/wlan_config_status_web_app.cgi"
	PathWLAN5    = "/wlan_config_status_web_app.cgi?v=11ac"
	PathTopology = "/device_home_network_status_web_app.cgi"
	PathDevices  = "/dashboard_device_status_web_app.cgi"
)

const (
	AdminUser = "admin"
	AdminPass = "adm1n pass/word+&=%" // exercises encodeURIComponent
	WiFiPass  = "wifi-SENTINEL-do-not-leak"

	PathEndsSession = "/device_home_nw_client_status_web_app.cgi"

	RootMAC, SatMAC   = "02:00:00:00:00:01", "02:00:00:00:00:02"
	RootSerial        = "SERIAL_1"
	BSSID24, BSSID5   = "02:00:00:00:01:24", "02:00:00:00:01:05"
	Client24, Client5 = "02:00:00:00:02:01", "02:00:00:00:02:02"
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

// LEID writes a MAC the way the device keys its access points.
func LEID(mac string) string {
	var n uint64
	for i, p := range strings.Split(mac, ":") {
		var b uint64
		fmt.Sscanf(p, "%02x", &b)
		n |= b << (8 * i)
	}
	return fmt.Sprint(n)
}

type Beacon struct {
	t   *testing.T
	srv *httptest.Server

	mu          sync.Mutex
	sid         string // the one valid session; "" = none
	nonce       string
	logins      int
	hits        []string
	StrayCommas bool            // send the topology with the stray commas the device is reported to emit
	BrokenWLAN  bool            // send wireless settings that are not JSON at all
	Ends        map[string]bool // extra paths that end the session (use SetEnds once requests are in flight)
	// Salt, when set, makes the fake an operator build that wants the hashed
	// password form: the challenge carries this salt and the login must carry
	// HashedResponse (the caller computes it) instead of the password itself.
	Salt, HashedResponse string
}

// New starts a fake Beacon 3.1 that is the root of a mesh with one Beacon 2
// satellite; it stops with the test.
func New(t *testing.T) *Beacon {
	f := &Beacon{t: t, Ends: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// URL is the fake's base URL (plain http on loopback).
func (f *Beacon) URL() string { return f.srv.URL }

// Close stops the fake, as a device that has gone away.
func (f *Beacon) Close() { f.srv.Close() }

// SetEnds makes a path end the session (or stop doing so).
func (f *Beacon) SetEnds(path string, ends bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ends {
		f.Ends[path] = true
	} else {
		delete(f.Ends, path)
	}
}

// Expire ends the current session, as an idle timeout or another login does.
func (f *Beacon) Expire() { f.mu.Lock(); f.sid = ""; f.mu.Unlock() }

// Seen reports the logins accepted and every request received, in order.
func (f *Beacon) Seen() (logins int, hits []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logins, append([]string(nil), f.hits...)
}

func unesc(s string) string { return strings.NewReplacer("-", "+", "_", "/", ".", "=").Replace(s) }

func (f *Beacon) endSession(w http.ResponseWriter) {
	f.sid = ""
	w.Header().Add("Set-Cookie", "sid=deleted; expires=Thu, 01 Jan 1970 00:00:00 GMT; Max-Age=0; path=/")
	w.Header().Set("Location", "/")
	w.WriteHeader(http.StatusFound)
}

func (f *Beacon) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	uri := r.URL.RequestURI()
	f.hits = append(f.hits, r.Method+" "+uri)
	body, _ := io.ReadAll(r.Body)

	if r.Method == http.MethodPost {
		switch uri {
		case "/login_web_app.cgi?nonce":
			form, _ := url.ParseQuery(string(body))
			if form.Get("userName") != AdminUser {
				json.NewEncoder(w).Encode(map[string]any{"result": 1})
				return
			}
			raw := make([]byte, 18)
			rand.Read(raw)
			f.nonce = base64.StdEncoding.EncodeToString(raw)
			der, _ := x509.MarshalPKIXPublicKey(&deviceKey(f.t).PublicKey)
			ch := map[string]any{
				"nonce": f.nonce, "randomKey": "rk+1/2=",
				"pubkey": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
			}
			if f.Salt != "" {
				ch["salt"] = f.Salt
			}
			json.NewEncoder(w).Encode(ch)
		case "/login_web_app.cgi":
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
	if uri == PathEndsSession || f.Ends[uri] {
		f.endSession(w)
		return
	}
	var v any
	switch uri {
	case PathLogout:
		f.sid = ""
		return
	case PathDevice:
		v = map[string]any{"device_cfg": []any{map[string]any{
			"ModelName": "Nokia WiFi Beacon 3.1", "SerialNumber": RootSerial, "HardwareVersion": "HW", "SoftwareVersion": "SW", "UpTime": 4242,
		}}}
	case PathWLAN24, PathWLAN5:
		if f.BrokenWLAN {
			fmt.Fprintf(w, `{"wlan_config_glb": [{"psks": [{"PreSharedKey": %q}], oops`, WiFiPass)
			return
		}
		net := func(ch int, cur string, enable int) map[string]any {
			return map[string]any{
				"SSID": "SSID_1", "Enable": enable, "Channel": ch, "AutoChannelEnable": 1,
				"X_ASB_COM_OperatingChannelBandwidth": "Auto", "X_ASB_COM_CurrentOperatingChannelBandwidth": cur,
				"TransmitPower": 100, "X_ASB_COM_Powerlevel": 100,
				"psks":           []any{map[string]any{"PreSharedKey": WiFiPass}},
				"radiusPassword": WiFiPass,
			}
		}
		if uri == PathWLAN24 {
			v = map[string]any{"wlan_config_glb": []any{net(1, "40MHz", 0), net(6, "20MHz", 1)}, "wlan_list": []any{map[string]any{"PreSharedKey": WiFiPass}}}
		} else {
			v = map[string]any{"wlan_config_glb11ac": []any{net(44, "80MHz", 1)}}
		}
	case PathTopology:
		cl := func(ip string, rssi any) map[string]any {
			return map[string]any{"ip-address": ip, "state": "associated", "sensing-data": map[string]any{"rssi-dbm": rssi, "seconds-since-seen": 3}}
		}
		root := map[string]any{
			"hw-model": "Nokia WiFi Beacon 3.1", "hostname": "beacon-1", "serial-num": RootSerial, "uptime-sec": 4242, "online": true,
			"radios": []any{
				map[string]any{"medium": "wifi-5", "ssids": []any{
					map[string]any{"ssid": "SSID_1", "bssid": BSSID5, "clients": map[string]any{Client5: cl("192.168.0.12", -48)}},
					map[string]any{"ssid": "", "bssid": "02:00:00:00:01:99"}, // a hidden backhaul network
				}},
				map[string]any{"medium": "wifi-24", "ssids": []any{
					// rssi as a string, and a zero for a client with no reading
					map[string]any{"ssid": "SSID_1", "bssid": BSSID24, "clients": []any{map[string]any{Client24: cl("192.168.0.11", "-61")}, map[string]any{"02:00:00:00:02:03": cl("192.168.0.13", 0)}}},
				}},
				map[string]any{"medium": "wifi-60"},
			},
		}
		sat := map[string]any{
			"hw-model": "Nokia WiFi Beacon 2", "hostname": "beacon-2", "serial-num": "SERIAL_2", "online": 1,
			"radios": []any{map[string]any{"medium": "wifi-24", "channel": 11, "ssids": []any{map[string]any{"ssid": "SSID_1", "bssid": "02:00:00:00:03:24"}}}},
		}
		v = map[string]any{"aps": []any{map[string]any{LEID(RootMAC): root}, map[string]any{LEID(SatMAC): sat}}}
		if f.StrayCommas {
			b, _ := json.Marshal(v)
			s := strings.Replace(string(b), `{"aps":[`, `{"aps":[,`, 1)
			s = strings.TrimSuffix(s, "]}") + ",]}"
			io.WriteString(w, s)
			return
		}
	case PathDevices:
		v = map[string]any{"device_cfg": []any{map[string]any{"HostName": "host-1", "MACAddress": strings.ToUpper(Client5), "Active": 1}}}
	default:
		f.t.Errorf("the reader asked for a path outside its list: %s", uri)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	json.NewEncoder(w).Encode(v)
}

// goodLogin opens the envelope the way the device must and checks every field
// the web application is described as sending.
func (f *Beacon) goodLogin(body string) bool {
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
	wantPW := AdminPass
	if f.Salt != "" {
		wantPW = f.HashedResponse
	}
	return err == nil && pw == wantPW && !strings.ContainsAny(got["response"], " /+&=") &&
		got["userhash"] == AdminUser && got["RandomKeyhash"] == "rk+1/2=" &&
		unesc(got["nonce"]) == f.nonce && unesc(got["enckey"]) == k64 && unesc(got["enciv"]) == v64 &&
		got["nohash"] == "1" && got["hPassword"] == "undefined"
}
