package catalog

import (
	"os"
	"testing"
)

// docs/24-support-matrix.md is generated; regenerate with
//
//	go run ./cmd/controller-sidecar support-matrix > docs/24-support-matrix.md
func TestSupportMatrixDocIsCurrent(t *testing.T) {
	b, err := os.ReadFile("../../docs/24-support-matrix.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != SupportMatrix() {
		t.Fatal("docs/24-support-matrix.md is stale: run `go run ./cmd/controller-sidecar support-matrix > docs/24-support-matrix.md`")
	}
}
