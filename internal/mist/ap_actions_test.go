package mist

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

func TestAPActionsLocateDisconnectAndScopedWxRule(t *testing.T) {
	const (
		siteID    = "11111111-2222-3333-4444-555555555555"
		apID      = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		otherAPID = "99999999-bbbb-cccc-dddd-eeeeeeeeeeee"
		otherTag  = "00000001-0000-0000-0000-000000000001"
		otherRule = "00000002-0000-0000-0000-000000000002"
		ourTagID  = "00000003-0000-0000-0000-000000000003"
		ourRuleID = "00000004-0000-0000-0000-000000000004"
	)

	var mu sync.Mutex
	var calls []string
	tags := []wxTagRecord{{ID: otherTag, Name: "unrelated-tag", Type: "match", Match: "client_mac", Op: "in", Values: []string{"020000999999"}}}
	rules := []wxRuleRecord{{ID: otherRule, Order: 99, Action: "allow", Enabled: true, ApplyTo: "site", SrcWxTags: []string{otherTag}}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		base := "/api/v1/sites/" + siteID
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && (r.URL.Path == base+"/devices/"+apID+"/locate" || r.URL.Path == base+"/devices/"+apID+"/unlocate"):
			w.Write([]byte(`{}`))
		case r.Method == http.MethodPost && r.URL.Path == base+"/clients/disconnect":
			w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == base+"/wxtags":
			json.NewEncoder(w).Encode(tags)
		case r.Method == http.MethodGet && r.URL.Path == base+"/wxrules":
			json.NewEncoder(w).Encode(rules)
		case r.Method == http.MethodPost && r.URL.Path == base+"/wxtags":
			var v wxTagRecord
			_ = json.Unmarshal(body, &v)
			v.ID = ourTagID
			tags = append(tags, v)
			json.NewEncoder(w).Encode(v)
		case r.Method == http.MethodPut && r.URL.Path == base+"/wxtags/"+ourTagID:
			var v wxTagRecord
			_ = json.Unmarshal(body, &v)
			v.ID = ourTagID
			for i := range tags {
				if tags[i].ID == ourTagID {
					tags[i] = v
				}
			}
			json.NewEncoder(w).Encode(v)
		case r.Method == http.MethodDelete && r.URL.Path == base+"/wxtags/"+ourTagID:
			kept := tags[:0]
			for _, x := range tags {
				if x.ID != ourTagID {
					kept = append(kept, x)
				}
			}
			tags = kept
			w.Write([]byte(`{}`))
		case r.Method == http.MethodPost && r.URL.Path == base+"/wxrules":
			var v wxRuleRecord
			_ = json.Unmarshal(body, &v)
			v.ID = ourRuleID
			rules = append(rules, v)
			json.NewEncoder(w).Encode(v)
		case r.Method == http.MethodDelete && r.URL.Path == base+"/wxrules/"+ourRuleID:
			kept := rules[:0]
			for _, x := range rules {
				if x.ID != ourRuleID {
					kept = append(kept, x)
				}
			}
			rules = kept
			w.Write([]byte(`{}`))
		default:
			http.Error(w, "unexpected path "+r.Method+" "+r.URL.Path, http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	cl, err := NewClient(Options{BaseURL: srv.URL, Token: "tok", SiteID: siteID, AllowAPActions: apID, AllowWLANWrite: true})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()

	// 1. Locate / Unlocate on the allowed AP works; another AP UUID is blocked by safety transport.
	if err := cl.LocateAP(ctx, apID, true); err != nil {
		t.Fatalf("LocateAP(true): %v", err)
	}
	if err := cl.LocateAP(ctx, apID, false); err != nil {
		t.Fatalf("LocateAP(false): %v", err)
	}
	if err := cl.LocateAP(ctx, otherAPID, true); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Fatalf("other AP locate must be blocked by safety transport, got %v", err)
	}

	// 2. Client disconnect normalizes colon-separated MACs and rejects broadcast/invalid MACs.
	if err := cl.DisconnectClients(ctx, []string{"02:00:00:AA:BB:CC"}); err != nil {
		t.Fatalf("DisconnectClients: %v", err)
	}
	if err := cl.DisconnectClients(ctx, []string{strings.Repeat("f", 12)}); err == nil {
		t.Fatal("broadcast MAC must be rejected")
	}

	// 3. SyncBlockedClients creates wxtag + AP-scoped wxrule, stays idempotent on repeat,
	// updates on MAC change, and deletes only its own rule/tag when cleared (leaving unrelated ones intact).
	changed, count, err := cl.SyncBlockedClients(ctx, apID, []string{"02:00:00:11:22:33"})
	if err != nil || !changed || count != 1 {
		t.Fatalf("initial sync: changed=%v count=%d err=%v", changed, count, err)
	}
	mu.Lock()
	beforeIdem := len(calls)
	mu.Unlock()
	changed, count, err = cl.SyncBlockedClients(ctx, apID, []string{"020000112233"})
	if err != nil || changed || count != 1 {
		t.Fatalf("idempotent sync: changed=%v count=%d err=%v", changed, count, err)
	}
	mu.Lock()
	idemCalls := calls[beforeIdem:]
	mu.Unlock()
	for _, c := range idemCalls {
		if !strings.HasPrefix(c, "GET ") {
			t.Fatalf("idempotent sync must not issue writes, saw %v", idemCalls)
		}
	}

	// Update with a second MAC.
	changed, count, err = cl.SyncBlockedClients(ctx, apID, []string{"02:00:00:11:22:33", "02:00:00:44:55:66"})
	if err != nil || !changed || count != 2 {
		t.Fatalf("expand sync: changed=%v count=%d err=%v", changed, count, err)
	}

	// Clear all blocked clients: our rule and tag are deleted; unrelated rule and tag survive.
	changed, count, err = cl.SyncBlockedClients(ctx, apID, nil)
	if err != nil || !changed || count != 0 {
		t.Fatalf("clear sync: changed=%v count=%d err=%v", changed, count, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(tags) != 1 || tags[0].ID != otherTag || len(rules) != 1 || rules[0].ID != otherRule {
		t.Fatalf("unrelated wxtag/wxrule disturbed: tags=%+v rules=%+v", tags, rules)
	}
}
