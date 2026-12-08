package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

const (
	fixture = "../../testdata/aoscx/synthetic-24sr10.json"
	eavMap  = "../../mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml"
)

func goodOpts(t *testing.T) labOpts {
	t.Helper()
	return labOpts{
		ConfigPath: "../../config.lab.example.yaml", FixturePath: fixture, MapPath: eavMap,
		IP: "10.0.0.9", MAC: "02:00:00:aa:00:07", AckUnadopted: true, AckIsolated: true,
		Interval: 50 * time.Millisecond, MaxAge: time.Minute,
	}
}

func TestLabExampleConfigValid(t *testing.T) {
	cfg, err := config.Load("../../config.lab.example.yaml")
	if err != nil || cfg.Mode != "lab" {
		t.Fatalf("%v %+v", err, cfg)
	}
}

func TestPlanLabRefusals(t *testing.T) {
	if _, err := planLab(goodOpts(t)); err != nil {
		t.Fatalf("good options must plan: %v", err)
	}
	tmp := t.TempDir()
	research := filepath.Join(tmp, "research.yaml")
	b, _ := os.ReadFile("../../config.example.yaml")
	os.WriteFile(research, b, 0o600)
	short := filepath.Join(tmp, "seed")
	os.WriteFile(short, []byte("short"), 0o600)
	apMap := filepath.Join(tmp, "map.yaml")
	os.WriteFile(apMap, []byte("persona: USW-EnterpriseXG-24\nports:\n  - {native: \"1/1/1\", idx: 1}\n"), 0o600)

	cases := map[string]struct {
		mut  func(*labOpts)
		want string
	}{
		"no isolated ack":   {func(o *labOpts) { o.AckIsolated = false }, "ack-isolated-controller"},
		"research mode":     {func(o *labOpts) { o.ConfigPath = research }, "mode: lab"},
		"real vendor MAC":   {func(o *labOpts) { o.MAC = "00:11:22:33:44:55" }, "locally administered"},
		"mac and seed":      {func(o *labOpts) { o.SeedFile = short }, "exactly one"},
		"short seed":        {func(o *labOpts) { o.MAC, o.SeedFile = "", short }, "seed"},
		"wrong persona map": {func(o *labOpts) { o.MapPath = apMap }, "port map is for persona"},
		"missing fixture":   {func(o *labOpts) { o.FixturePath = "" }, "required"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			o := goodOpts(t)
			tc.mut(&o)
			_, err := planLab(o)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

// miniController performs the real inform adoption handshake and records the
// latest payload and which URLs it was asked on.
type miniController struct {
	mu       sync.Mutex
	payload  map[string]any
	byModel  map[string]map[string]any // latest payload per device model
	defaults map[string]int            // default-key informs per device model (= a device asking to be adopted)
	paths    map[string]int
	srv      *httptest.Server
}

func newMini(t *testing.T) *miniController {
	t.Helper()
	const adoptKey = "00112233445566778899aabbccddeeff"
	m := &miniController{paths: map[string]int{}, byModel: map[string]map[string]any{}, defaults: map[string]int{}}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		pkt, err := inform.Decode(body, inform.DefaultKey)
		usedDefault := err == nil
		if !usedDefault {
			if pkt, err = inform.Decode(body, adoptKey); err != nil {
				http.Error(w, "bad", 400)
				return
			}
		}
		var p map[string]any
		_ = json.Unmarshal(pkt.Payload, &p)
		m.mu.Lock()
		m.payload = p
		if mdl, ok := p["model"].(string); ok {
			m.byModel[mdl] = p
			if usedDefault {
				m.defaults[mdl]++
			}
		}
		m.paths[r.URL.Path]++
		m.mu.Unlock()
		key, reply := adoptKey, `{"_type":"noop","interval":1}`
		if usedDefault {
			// a hostile/misdirected URI on a different host: must be refused
			key, reply = inform.DefaultKey, `{"_type":"cmd","cmd":"set-adopt","key":"`+adoptKey+`","uri":"http://192.0.2.77:8080/inform"}`
		}
		enc, _ := (&inform.Packet{MAC: pkt.MAC, Payload: []byte(reply)}).Encode(key)
		w.Write(enc)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *miniController) defaultInforms(model string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.defaults[model]
}

func (m *miniController) latestModel(model string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byModel[model]
}

func (m *miniController) latest() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.payload
}

func TestLabEndToEndAgainstLoopbackController(t *testing.T) {
	mini := newMini(t)
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "lab.yaml")
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	cfg := strings.Replace(string(b), "http://192.0.2.10:8080/inform", mini.srv.URL+"/inform", 1)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	o := goodOpts(t)
	o.ConfigPath = cfgPath
	o.Duration = 2 * time.Second

	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("runLab: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"SYNTHETIC device", "USWF001", "controller-db", "state=CONNECTED"} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
	p := mini.latest()
	if p["model"] != "USWF001" {
		t.Fatalf("model = %v", p["model"])
	}
	rows, _ := p["port_table"].([]any)
	if len(rows) != 29 {
		t.Fatalf("port_table rows = %d", len(rows))
	}
	r1 := rows[0].(map[string]any)
	if r1["up"] != true || r1["speed"] != float64(10000) || r1["poe_power"] != "23.10" {
		t.Errorf("port 1 should show fixture state: %v", r1)
	}
	r24 := rows[23].(map[string]any) // 1/1/24 absent from the fixture
	if _, has := r24["up"]; has {
		t.Errorf("port 24 unobserved but reports up: %v", r24)
	}
	r29 := rows[28].(map[string]any) // no CX counterpart
	if _, has := r29["up"]; has {
		t.Errorf("port 29 has no CX counterpart but reports up: %v", r29)
	}
}

// The persona is chosen from the hardware: no persona, no manifest given.
func TestPersonaChosenFromTheDevice(t *testing.T) {
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	c := strings.Replace(string(b), `unifi_model: "EAV-XG-24-PoE"`, `unifi_model: "auto"`, 1)
	c = strings.Replace(c, `unifi_model: "E7"`, `unifi_model: "auto"`, 1)
	p := filepath.Join(t.TempDir(), "auto.yaml")
	if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
		t.Fatal(err)
	}
	o := goodOpts(t)
	o.ConfigPath, o.MapPath = p, ""
	plan, err := planLab(o)
	if err != nil {
		t.Fatal(err)
	}
	if plan.persona.Name != "EAV-XG-24-PoE" || plan.pm == nil || len(plan.pm.Ports) != len(plan.layout) || len(plan.layout) == 0 {
		t.Fatalf("persona %s, %d mapped, %d derived", plan.persona.Name, len(plan.pm.Ports), len(plan.layout))
	}
}
