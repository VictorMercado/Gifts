#!/usr/bin/env bash
# Deploy the gift app with Docker: pull the latest code, build an image,
# swap the running container, wait for its health check, and roll back to
# the previous image if the new one never becomes healthy.
#
# Meant to be run by a webhook on the server, from the repo checkout:
#   ./deploy.sh
#
# Settings (environment variables, all optional):
#   APP=gifts           container and image name
#   PORT=8095           host port published to the app's :8080
#   BIND=0.0.0.0        host address to publish on (127.0.0.1 = local only)
#   VOLUME=gifts-data   named volume (or host path) mounted at /data
#   BRANCH=main         branch to deploy
#   SKIP_PULL=1         build the checkout as-is, without git pull
#   KEEP_IMAGES=3       how many older image builds to keep for rollback
#   NTFY_URL=...        ntfy topic notified after a successful deploy
#                       (default https://ntfy.sh/deploy-gifts-netarc-app; empty = off)
set -euo pipefail

APP="${APP:-gifts}"
PORT="${PORT:-8095}"
BIND="${BIND:-0.0.0.0}"
VOLUME="${VOLUME:-${APP}-data}"
BRANCH="${BRANCH:-main}"
KEEP_IMAGES="${KEEP_IMAGES:-3}"
HEALTH_TIMEOUT="${HEALTH_TIMEOUT:-60}"
NTFY_URL="${NTFY_URL-https://ntfy.sh/deploy-gifts-netarc-app}"

cd "$(dirname "$(readlink -f "$0")")"
log() { printf '%s [deploy] %s\n' "$(date '+%F %T')" "$*"; }

# One deploy at a time: a second webhook call waits for the first to finish.
exec 9>"/tmp/${APP}-deploy.lock"
if command -v flock >/dev/null; then flock 9; fi

# 1. Code
if [[ "${SKIP_PULL:-}" != 1 ]]; then
  log "pulling origin/$BRANCH"
  git fetch --quiet origin "$BRANCH"
  git checkout --quiet "$BRANCH"
  git merge --quiet --ff-only "origin/$BRANCH"   # refuses to clobber local edits
fi
REV="$(git rev-parse --short HEAD)"
log "revision $REV: $(git log -1 --format=%s)"

# 2. Image
log "building $APP:$REV"
docker build --pull --quiet --label "app=$APP" --label "rev=$REV" -t "$APP:$REV" -t "$APP:latest" . >/dev/null

# 3. Swap the container (remember the old image for rollback)
PREV_IMAGE="$(docker inspect -f '{{.Config.Image}}' "$APP" 2>/dev/null || true)"
run() {
  docker run -d --name "$APP" --restart unless-stopped \
    -p "$BIND:$PORT:8080" -v "$VOLUME:/data" \
    --label "app=$APP" "$1" >/dev/null
}
docker rm -f "$APP" >/dev/null 2>&1 || true
log "starting $APP:$REV on $BIND:$PORT (data: $VOLUME)"
run "$APP:$REV"

# 4. Health check, with rollback
waited=0
while :; do
  status="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$APP" 2>/dev/null || echo missing)"
  [[ "$status" == healthy ]] && break
  if [[ "$status" == unhealthy || "$status" == exited || "$status" == missing || $waited -ge $HEALTH_TIMEOUT ]]; then
    log "new container is $status after ${waited}s; last logs:"
    docker logs --tail 20 "$APP" 2>&1 | sed 's/^/    /' || true
    if [[ -n "$PREV_IMAGE" && "$PREV_IMAGE" != "$APP:$REV" ]]; then
      log "rolling back to $PREV_IMAGE"
      docker rm -f "$APP" >/dev/null 2>&1 || true
      run "$PREV_IMAGE"
    fi
    exit 1
  fi
  sleep 2; waited=$((waited + 2))
done
log "healthy after ${waited}s"

# 5. Tidy: keep the newest few builds for rollback, drop the rest.
{ docker images "$APP" --format '{{.Tag}}' | grep -vx -e latest -e "$REV" || true; } | tail -n +"$KEEP_IMAGES" \
  | while read -r tag; do docker rmi "$APP:$tag" >/dev/null 2>&1 || true; done
docker image prune -f --filter "label=app=$APP" >/dev/null 2>&1 || true

# First run: the app prints a one-time admin setup link.
if docker logs "$APP" 2>&1 | grep -q 'Admin setup'; then
  log "first start: $(docker logs "$APP" 2>&1 | grep 'Admin setup' | tail -1 | sed 's/.*: //')"
fi
log "deployed $REV"

# 6. Notify (never fails the deploy).
if [[ -n "$NTFY_URL" ]]; then
  curl -fsS -m 10 -o /dev/null \
    -H "Title: $APP deployed ($REV)" \
    -H "Tags: white_check_mark,gift" \
    -d "$(git log -1 --format=%s) · healthy in ${waited}s" \
    "$NTFY_URL" && log "notified $NTFY_URL" || log "ntfy notification failed"
fi
