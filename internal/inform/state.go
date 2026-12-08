package inform

// controller-sidecar addition: session state export/restore, so a restarted sidecar
// keeps its adoption instead of returning to "pending" (docs/04: "Sidecar
// restart: stable identities and adoption state; no duplicate adopted
// devices"). Upstream keeps all of this in memory only.
//
// SessionState contains the adoption authkey, which is a secret: it must only
// ever be written to a 0600 file (see internal/statestore) and never logged.

import "encoding/json"

// SessionState is the part of a Session that must survive a restart.
type SessionState struct {
	Key        string                     `json:"key"`
	Cfgversion string                     `json:"cfgversion"`
	Adopted    bool                       `json:"adopted"`
	UseAESGCM  bool                       `json:"use_aes_gcm"`
	InformURL  string                     `json:"inform_url"`
	Version    string                     `json:"version"` // firmware version, which an emulated upgrade changes
	Setstate   map[string]json.RawMessage `json:"setstate,omitempty"`
}

// State exports the persistable state.
func (s *Session) State() SessionState {
	st := SessionState{
		Key: s.key, Cfgversion: s.cfgversion, Adopted: s.adopted, UseAESGCM: s.useAESGCM,
		InformURL: s.informURL, Version: s.desc.Version,
	}
	if len(s.setstate) > 0 {
		st.Setstate = make(map[string]json.RawMessage, len(s.setstate))
		for k, v := range s.setstate {
			st.Setstate[k] = append(json.RawMessage(nil), v...)
		}
	}
	return st
}

// Restore applies a previously exported state. Only an adopted state is
// meaningful: restoring a pending device is a no-op (it already is one).
//
// The saved InformURL is deliberately NOT applied: the session keeps the URL it
// was constructed with, which comes from the operator's configuration. So a
// changed controller address in config takes effect on restart, and a tampered
// or stale state file can never redirect the device (D-022). The field is kept
// in SessionState for diagnostics only. The boot clock is not restored: a
// restarted sidecar has genuinely just booted.
func (s *Session) Restore(st SessionState) {
	if !st.Adopted || st.Key == "" {
		return
	}
	s.key, s.adopted = st.Key, true
	if st.Cfgversion != "" {
		s.cfgversion = st.Cfgversion
	}
	s.useAESGCM = st.UseAESGCM
	if st.Version != "" {
		s.desc.Version = st.Version
	}
	if len(st.Setstate) > 0 {
		s.setstate = make(map[string]json.RawMessage, len(st.Setstate))
		for k, v := range st.Setstate {
			s.setstate[k] = append(json.RawMessage(nil), v...)
		}
	}
}
