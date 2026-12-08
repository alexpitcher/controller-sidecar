package connector

import (
	"context"
	"strings"
	"testing"
)

func TestRegistryBuildsByTypeAndRefusesUnknown(t *testing.T) {
	RegisterSwitch("test-sw", func(context.Context, Settings) (SwitchReader, error) { return nil, nil })
	RegisterAP("test-ap", func(context.Context, Settings) (APReader, error) { return nil, nil })
	if _, err := NewSwitch(context.Background(), "test-sw", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAP(context.Background(), "test-ap", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSwitch(context.Background(), "nope", nil); err == nil || !strings.Contains(err.Error(), "test-sw") {
		t.Fatalf("an unknown type must be refused and list what exists: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a duplicate registration must panic")
		}
	}()
	RegisterSwitch("test-sw", nil)
}
