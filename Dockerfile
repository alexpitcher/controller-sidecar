# controller-sidecar container image: one static binary on a distroless base.
# Build:  docker build -t controller-sidecar:0.1.0 --build-arg VERSION=0.1.0 .
# Needs BuildKit (the default in Docker 23+; with Compose v5 install the buildx plugin).
# Run it with compose (deploy/container/compose.yaml); read docs/22-container.md first.
FROM docker.io/library/golang:1.24 AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/controller-sidecar ./cmd/controller-sidecar \
 && mkdir -p /out/state /out/etc

FROM gcr.io/distroless/static-debian12:nonroot
# uid/gid 65532 ("nonroot"). The state volume and the config directory must be owned by it.
COPY --from=build /out/controller-sidecar /usr/local/bin/controller-sidecar
COPY --from=build --chown=65532:65532 --chmod=0700 /out/state /var/lib/controller-sidecar
COPY --from=build --chown=65532:65532 /out/etc /etc/controller-sidecar
ENV STATE_DIRECTORY=/var/lib/controller-sidecar
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/controller-sidecar"]
# Configuration: SIDECAR_* environment variables, or a config.yaml written by `setup`
# and mounted at /etc/controller-sidecar (docs/22-container.md).
CMD ["run"]
