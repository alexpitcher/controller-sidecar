.PHONY: dist test vet fmt-check scan scan-history inbox inbox-check check ci run-example

test:
	go test ./... -race -count=1

vet:
	go vet ./...

fmt-check:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && echo "gofmt needed" && exit 1)

# Fails if a real-looking MAC or a secret is tracked. To prove YOUR real values
# are absent from the tree and every commit, keep a LOCAL untracked file of them
# (one per line) and run:
#   SIDECAR_DENYLIST=~/my-identifiers.txt make scan-history
scan:
	go run ./cmd/controller-sidecar scan-identifiers

scan-history:
	go run ./cmd/controller-sidecar scan-identifiers -history

inbox:
	go run ./cmd/controller-sidecar inbox

inbox-check:
	go run ./cmd/controller-sidecar inbox -check

check: fmt-check vet test

# what CI runs
ci: fmt-check vet test scan inbox-check

run-example:
	go run ./cmd/controller-sidecar validate-config config.example.yaml
	go run ./cmd/controller-sidecar render-fixture testdata/aoscx/synthetic-24sr10.json mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml

# Release binaries: static, one file each (the port manifests are built in).
VERSION ?= dev
dist:
	rm -rf dist && mkdir dist
	for arch in amd64 arm64; do \
	  CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o dist/controller-sidecar-linux-$$arch ./cmd/controller-sidecar || exit 1; \
	done
	cd dist && sha256sum controller-sidecar-linux-* > SHA256SUMS
