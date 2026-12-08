package conformance

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// FakeSwitch is the smallest reader that satisfies the contract: the reference
// for what "correct" looks like, and a stand-in for tests elsewhere.
type FakeSwitch struct {
	mu     sync.Mutex
	Ports  []model.PortSpec
	closed bool
}

// NewFakeSwitch returns a fake with n access ports named 1/1/1.. .
func NewFakeSwitch(n int) *FakeSwitch {
	f := &FakeSwitch{}
	for i := 1; i <= n; i++ {
		f.Ports = append(f.Ports, model.PortSpec{NativeID: portName(i), Kind: model.KindAccess})
	}
	return f
}

func portName(i int) string {
	return "1/1/" + itoa(i)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

func (f *FakeSwitch) Vendor() string { return "fake" }

func (f *FakeSwitch) Identify(ctx context.Context) (connector.Identity, error) {
	if err := ctx.Err(); err != nil {
		return connector.Identity{}, err
	}
	return connector.Identity{Layout: append([]model.PortSpec(nil), f.Ports...)}, nil
}

func (f *FakeSwitch) Fetch(ctx context.Context) (model.SwitchSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.SwitchSnapshot{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return model.SwitchSnapshot{}, errors.New("fake: closed")
	}
	s := model.SwitchSnapshot{Source: "fake", Provenance: "fake device", ObservedAt: time.Now(), Health: model.SourceOK}
	for _, p := range f.Ports {
		s.Ports = append(s.Ports, model.Port{NativeID: p.NativeID})
	}
	return s, nil
}

func (f *FakeSwitch) Close(context.Context) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

var _ connector.SwitchReader = (*FakeSwitch)(nil)

// FakeAP is the smallest APReader that satisfies the contract.
type FakeAP struct {
	mu     sync.Mutex
	Model  string
	Bands  []string
	closed bool
}

// NewFakeAP returns a dual-band fake of the given model.
func NewFakeAP(modelName string) *FakeAP {
	return &FakeAP{Model: modelName, Bands: []string{"2.4", "5"}}
}

func (f *FakeAP) Vendor() string { return "fake" }

func (f *FakeAP) Identify(ctx context.Context) (connector.APIdentity, error) {
	if err := ctx.Err(); err != nil {
		return connector.APIdentity{}, err
	}
	return connector.APIdentity{Model: f.Model, Bands: append([]string(nil), f.Bands...)}, nil
}

func (f *FakeAP) Fetch(ctx context.Context) (model.APSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.APSnapshot{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return model.APSnapshot{}, errors.New("fake: closed")
	}
	s := model.APSnapshot{Source: "fake", Provenance: "fake device", ObservedAt: time.Now(), Health: model.SourceOK}
	for _, b := range f.Bands {
		s.Radios = append(s.Radios, model.APRadio{Band: b})
	}
	return s, nil
}

func (f *FakeAP) Close(context.Context) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

var _ connector.APReader = (*FakeAP)(nil)
