# syntax=docker/dockerfile:1
#
# RouteVPN Core image: one image, five binaries (/app/api, /app/worker,
# /app/nodegw, /app/migrate, /app/admin). The runtime stage is distroless/static (no
# shell, no package manager) and runs as the unprivileged "nonroot" user (UID 65532).
# See docs/operations/deployment.md.

ARG GO_VERSION=1.27.5

FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 \
    GOTOOLCHAIN=local \
    GOFLAGS=-trimpath

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download && go mod verify

COPY . .

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    pkg=github.com/rtlbd/routevpn-core/internal/platform/buildinfo; \
    ldflags="-s -w -X ${pkg}.version=${VERSION} -X ${pkg}.commit=${COMMIT} -X ${pkg}.buildTime=${BUILD_TIME}"; \
    for cmd in api worker nodegw migrate admin; do \
      go build -ldflags "${ldflags}" -o "/out/${cmd}" "./cmd/${cmd}"; \
    done

FROM gcr.io/distroless/static-debian13:nonroot AS runtime
LABEL org.opencontainers.image.title="routevpn-core" \
      org.opencontainers.image.description="RouteVPN Core control plane (API, worker, node gateway, migrate, admin CLI)" \
      org.opencontainers.image.source="https://github.com/rtlbd/routevpn-core"
COPY --from=build /out/ /app/
# The licence of the country list built into the binaries (ADR-0058).
COPY internal/ipcountry/countries.LICENSE /app/licenses/dbip-country-lite.txt
USER nonroot:nonroot
EXPOSE 8080 9091 9443
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s --retries=3 CMD ["/app/api", "healthcheck"]
CMD ["/app/api"]
