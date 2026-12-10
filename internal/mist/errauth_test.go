package mist

import (
	"errors"
	"fmt"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// A refused token is Mist's ErrAuth and, to code that knows no vendor,
// connector.ErrAuth (issue #7).
func TestErrAuthIsTheNeutralRefusalToo(t *testing.T) {
	wrapped := fmt.Errorf("create: %w", ErrAuth)
	if !errors.Is(wrapped, ErrAuth) || !errors.Is(wrapped, connector.ErrAuth) {
		t.Fatal("ErrAuth must match itself and connector.ErrAuth")
	}
	if errors.Is(ErrBudgetExhausted, connector.ErrAuth) {
		t.Fatal("only a refused credential is connector.ErrAuth")
	}
	if ErrAuth.Error() != "mist: token rejected (HTTP 401/403)" {
		t.Fatalf("wording changed: %q", ErrAuth)
	}
}
