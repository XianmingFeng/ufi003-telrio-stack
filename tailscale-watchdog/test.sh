#!/bin/sh
# Simulated checks for tailscale-watchdog.sh; never touches the real service.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ts-watchdog-test.XXXXXX")
chmod 700 "$work"
mkdir -p "$work/bin" "$work/state"
echo "workdir: $work"

cat > "$work/route-wifi" <<'EOF'
Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
wlan0	00000000	0101A8C0	0003	0	0	600	00000000	0	0	0
EOF
cat > "$work/route-nowifi" <<'EOF'
Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0101A8C0	0003	0	0	600	00000000	0	0	0
EOF
cat > "$work/bin/systemctl" <<EOF
#!/bin/sh
echo "\$@" >> "$work/systemctl.log"
exit 0
EOF
cat > "$work/bin/tailscale" <<EOF
#!/bin/sh
cat "$work/status.json"
EOF
cat > "$work/bin/tailscale-broken" <<'EOF'
#!/bin/sh
exit 1
EOF
chmod +x "$work/bin/systemctl" "$work/bin/tailscale" "$work/bin/tailscale-broken"

wd() {
    STATE_DIR=${STATE_DIR:-$work/state} \
    TAILSCALE_BIN=${TAILSCALE_BIN:-$work/bin/tailscale} \
    SYSTEMCTL_BIN=$work/bin/systemctl \
    ROUTE_FILE=${ROUTE_FILE:-$work/route-wifi} \
    TIMEOUT_BIN=${TIMEOUT_BIN:-timeout} \
    FAIL_THRESHOLD=${FAIL_THRESHOLD:-3} \
    COOLDOWN=${COOLDOWN:-600} \
    "$here/tailscale-watchdog.sh" >> "$work/out.log" 2>&1
}
status() {
    cat > "$work/status.json" <<EOF
{
  "BackendState": "$1",
  "Self": {
    "HostName": "example-host",
    "Online": $2
  },
  "Peer": null
}
EOF
}
restarts() { [ -f "$work/systemctl.log" ] && wc -l < "$work/systemctl.log" | tr -d ' ' || echo 0; }
fails() { cat "$work/state/fails" 2>/dev/null || echo none; }
check() { [ "$1" = "$2" ] || { echo "FAIL: $3 (got '$1' want '$2')"; echo "--- log"; cat "$work/out.log"; exit 1; }; echo "ok: $3"; }

status Running true
wd
check "$(fails)" none "healthy clears counter"
check "$(restarts)" 0 "healthy does not restart"

status Running false
wd
check "$(fails)" 1 "first failure counted"
wd
check "$(fails)" 2 "second failure counted"
wd
check "$(fails)" none "third failure restarts and resets"
check "$(restarts)" 1 "tailscaled restarted after threshold"
check "$(cat "$work/systemctl.log")" "restart tailscaled.service" "restart command"

wd
check "$(fails)" 1 "counter restarts after a restart"
wd
check "$(fails)" 2 "second failure after restart"
wd
check "$(fails)" 3 "cooldown blocks immediate second restart"
check "$(restarts)" 1 "no restart during cooldown"
echo 0 > "$work/state/last-restart"
wd
check "$(restarts)" 2 "restart allowed after cooldown elapsed"

status NeedsLogin false
wd
check "$(fails)" none "NeedsLogin resets counter without restart"
check "$(restarts)" 2 "NeedsLogin does not restart"

status Running true
wd
check "$(fails)" none "healthy after transient state"

echo 0 > "$work/state/last-restart"
TAILSCALE_BIN="$work/bin/tailscale-broken" wd
check "$(fails)" 1 "status query failure counted"
TAILSCALE_BIN="$work/bin/tailscale-broken" wd
TAILSCALE_BIN="$work/bin/tailscale-broken" wd
check "$(restarts)" 3 "query failures trigger restart"

status Running false
ROUTE_FILE="$work/route-nowifi" wd
check "$(fails)" none "no Wi-Fi route resets counter"
check "$(restarts)" 3 "no Wi-Fi route does not restart"

status Running false
ROUTE_FILE="$work/route-wifi" wd
check "$(fails)" 1 "failure counter works after Wi-Fi returns"

echo "ALL WATCHDOG TESTS PASSED"
