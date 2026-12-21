# ---------------------------------------------------------------------------
# Build stage: compile a static binary.
# ---------------------------------------------------------------------------
FROM golang:1.27-alpine AS build
WORKDIR /src

# Dependency manifests first, so editing source does not invalidate the module
# download layer.
COPY go.mod ./
RUN go mod download

# Only source needed for the binary; .dockerignore remains the safety net.
COPY main.go ./

# Version is injected so the running image is traceable to a commit (FR-05).
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
        -trimpath \
        -ldflags="-s -w -X main.version=${VERSION}" \
        -o /out/app .

# ---------------------------------------------------------------------------
# Runtime stage: minimal image, dedicated non-root user (FR-07).
# ---------------------------------------------------------------------------
FROM alpine:3.25

# Fixed UID/GID keeps the identity stable across rebuilds and lets an
# orchestrator assert runAsNonRoot.
RUN addgroup -S -g 10001 app && adduser -S -u 10001 -G app -H -s /sbin/nologin app

WORKDIR /app
# Binary stays root-owned and read-only to the runtime user: least privilege.
COPY --from=build /out/app /app/app

USER 10001:10001
EXPOSE 9000

# Uses the liveness endpoint only, so a healthy process is not restarted
# because a dependency is briefly unavailable.
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:9000/health || exit 1

ENTRYPOINT ["/app/app"]
