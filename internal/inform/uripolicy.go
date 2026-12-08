package inform

// SetInformURLPolicy installs a check applied to the URI in a controller
// set-adopt command (controller-sidecar addition). When it returns false the URI is
// ignored, the session keeps its current inform URL, and Apply reports
// EffectInformURLRejected. nil restores upstream behaviour (accept any).
func (s *Session) SetInformURLPolicy(allowed func(string) bool) { s.uriAllowed = allowed }
