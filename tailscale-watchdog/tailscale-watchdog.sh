#!/bin/sh
# Keep Tailscale reachable: restart tailscaled when the control connection is
# stuck while Wi-Fi and the process itself are fine.
set -eu
umask 077

TAILSCALE_BIN=${TAILSCALE_BIN:-/usr/bin/tailscale}
TIMEOUT_BIN=${TIMEOUT_BIN:-/usr/bin/timeout}
SYSTEMCTL_BIN=${SYSTEMCTL_BIN:-/usr/bin/systemctl}
STATE_DIR=${STATE_DIR:-/run/tailscale-watchdog}
ROUTE_FILE=${ROUTE_FILE:-/proc/net/route}
FAIL_THRESHOLD=${FAIL_THRESHOLD:-3}
COOLDOWN=${COOLDOWN:-600}

log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) tailscale-watchdog: $*"; }
save() { printf '%s\n' "$1" > "$2.tmp" && mv -f "$2.tmp" "$2"; }

mkdir -p "$STATE_DIR"
chmod 700 "$STATE_DIR"
COUNT_FILE=$STATE_DIR/fails
LAST_FILE=$STATE_DIR/last-restart

# Wi-Fi down: not a Tailscale problem, reset and wait.
if ! awk '$1=="wlan0" && $2=="00000000" { ok=1 } END { exit !ok }' "$ROUTE_FILE"; then
    rm -f "$COUNT_FILE"
    exit 0
fi

status=""
state=""
online=""
if status=$("$TIMEOUT_BIN" 10 "$TAILSCALE_BIN" status --json --peers=false 2>/dev/null); then
    state=$(printf '%s\n' "$status" | sed -n 's/^[[:space:]]*"BackendState":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
    online=$(printf '%s\n' "$status" | awk '
        /"Self": \{/ { self=1; next }
        self && /"Peer": \{/ { self=0 }
        self && /"Online":/ { if ($0 ~ /true/) print "true"; else print "false"; exit }
    ')
fi

if [ "$state" = "Running" ] && [ "$online" = "true" ]; then
    rm -f "$COUNT_FILE"
    exit 0
fi

# States where a restart cannot help: reset and let the user act.
case "$state" in
    NeedsLogin|Stopped|Starting|NoState|NeedsMachineAuth)
        rm -f "$COUNT_FILE"
        exit 0
        ;;
esac

count=0
[ -f "$COUNT_FILE" ] && count=$(cat "$COUNT_FILE" 2>/dev/null || echo 0)
case "$count" in ''|*[!0-9]*) count=0 ;; esac
count=$((count + 1))
save "$count" "$COUNT_FILE"
log "unhealthy state=${state:-query-failed} online=${online:-unknown} fails=$count"
if [ "$count" -lt "$FAIL_THRESHOLD" ]; then
    exit 0
fi

now=$(date +%s)
last=0
[ -f "$LAST_FILE" ] && last=$(cat "$LAST_FILE" 2>/dev/null || echo 0)
case "$last" in ''|*[!0-9]*) last=0 ;; esac
if [ $((now - last)) -lt "$COOLDOWN" ]; then
    log "cooldown: last restart $((now - last))s ago"
    exit 0
fi

log "restarting tailscaled"
save "$now" "$LAST_FILE"
rm -f "$COUNT_FILE"
if "$SYSTEMCTL_BIN" restart tailscaled.service; then
    log "tailscaled restarted"
else
    log "restart failed"
fi
