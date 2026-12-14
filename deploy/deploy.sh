#!/usr/bin/env bash
#
# Deploy a published image to staging, then verify health and traceability.
#
# Two transports:
#   ./deploy/deploy.sh             remote: SSH + docker compose on STAGING_HOST
#   ./deploy/deploy.sh --local     this machine: podman compose, pulling the
#                                  published image (assignment evidence path)
#
# Required environment:
#   IMAGE_REF        exact image reference, e.g. ghcr.io/owner/repo:sha-<sha>
#
# Remote mode also requires:
#   STAGING_HOST     hostname or IP of the staging host
#   STAGING_USER     SSH user (member of the docker group)
#   STAGING_SSH_KEY  private key contents (from GitHub Actions secrets)
#
# Optional environment:
#   STAGING_PORT       SSH port (default 22)
#   STAGING_APP_PORT   host port for the app (default 9000)
#   STAGING_BIND_ADDR  host interface to publish on (default 127.0.0.1)
#   STAGING_DIR        remote working directory (default ~/npontu-staging)
#   EXPECTED_VERSION   compare with the "version" reported by /health
#
# No secrets are echoed: ssh runs with BatchMode and this script never uses
# `set -x`, so key material and tokens cannot reach the workflow log.

set -euo pipefail
umask 077

LOCAL_MODE=false
if [ "${1:-}" = "--local" ]; then
  LOCAL_MODE=true
fi

: "${IMAGE_REF:?IMAGE_REF is required}"
APP_PORT="${STAGING_APP_PORT:-9000}"
BIND_ADDR="${STAGING_BIND_ADDR:-127.0.0.1}"

# Verifies the health body, and that the running image is the expected commit.
check_health() {
  local body=$1
  echo "Health response: $body"
  if [ -n "${EXPECTED_VERSION:-}" ]; then
    case "$body" in
      *"\"version\":\"$EXPECTED_VERSION\""*)
        echo "Verified running version $EXPECTED_VERSION" ;;
      *)
        echo "::error::deployed version does not match expected $EXPECTED_VERSION" >&2
        return 1 ;;
    esac
  fi
}

# ---------------------------------------------------------------------------
# Local transport: run the published image on this machine.
# ---------------------------------------------------------------------------
if $LOCAL_MODE; then
  command -v podman >/dev/null || { echo "podman is required for --local" >&2; exit 1; }

  echo "Deploying $IMAGE_REF locally on port $APP_PORT"
  IMAGE_REF="$IMAGE_REF" APP_PORT="$APP_PORT" BIND_ADDR="$BIND_ADDR" \
    podman compose -f deploy/docker-compose.yml up -d

  body=""
  for _ in $(seq 1 30); do
    if body=$(curl -fsS --max-time 5 "http://127.0.0.1:${APP_PORT}/health"); then
      break
    fi
    sleep 2
  done
  [ -n "$body" ] || { echo "health check did not pass after 60s" >&2; exit 1; }

  check_health "$body"
  echo "Deployment succeeded"
  exit 0
fi

# ---------------------------------------------------------------------------
# Remote transport: SSH + docker compose on the staging host.
# ---------------------------------------------------------------------------
: "${STAGING_HOST:?STAGING_HOST is required}"
: "${STAGING_USER:?STAGING_USER is required}"
: "${STAGING_SSH_KEY:?STAGING_SSH_KEY is required}"

SSH_PORT="${STAGING_PORT:-22}"
REMOTE_DIR="${STAGING_DIR:-npontu-staging}"

KEY_FILE="$(mktemp)"
trap 'rm -f "$KEY_FILE"' EXIT
printf '%s\n' "$STAGING_SSH_KEY" > "$KEY_FILE"

SSH=(ssh -i "$KEY_FILE" -p "$SSH_PORT"
    -o BatchMode=yes
    -o StrictHostKeyChecking=accept-new
    -o ConnectTimeout=15
    "$STAGING_USER@$STAGING_HOST")

echo "Deploying $IMAGE_REF to $STAGING_USER@$STAGING_HOST:$APP_PORT"

# 1. Put the compose file where the remote host expects it.
"${SSH[@]}" "mkdir -p '$REMOTE_DIR'"
"${SSH[@]}" "cat > '$REMOTE_DIR/docker-compose.yml'" < deploy/docker-compose.yml

# 2. Pull and start. Remote arguments are passed positionally so nothing is
#    interpolated into a shell string.
"${SSH[@]}" bash -s -- "$REMOTE_DIR" "$IMAGE_REF" "$APP_PORT" "$BIND_ADDR" <<'REMOTE'
set -euo pipefail
cd "$1"
export IMAGE_REF="$2" APP_PORT="$3" BIND_ADDR="$4"
docker compose pull --quiet
docker compose up -d --remove-orphans
REMOTE

# 3. Verify health. Retries cover image pull + startup time.
echo "Verifying health on port $APP_PORT"
body=$("${SSH[@]}" bash -s -- "$APP_PORT" <<'REMOTE'
set -euo pipefail
for _ in $(seq 1 30); do
  if body=$(curl -fsS --max-time 5 "http://127.0.0.1:$1/health"); then
    echo "$body"; exit 0
  fi
  sleep 2
done
echo "health check did not pass after 60s" >&2
exit 1
REMOTE
)

check_health "$body"
echo "Deployment succeeded"
