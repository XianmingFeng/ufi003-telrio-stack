#!/bin/sh
set -eu
umask 077
cd /root/ts-watchdog-stage
test "$(hostname)" = "${TARGET_HOST:-example-node}"
sha256sum -c SHA256SUMS
install -m 755 tailscale-watchdog.sh /usr/local/sbin/tailscale-watchdog
install -m 644 tailscale-watchdog.service /etc/systemd/system/tailscale-watchdog.service
install -m 644 tailscale-watchdog.timer /etc/systemd/system/tailscale-watchdog.timer
systemctl daemon-reload
systemd-analyze verify /etc/systemd/system/tailscale-watchdog.service /etc/systemd/system/tailscale-watchdog.timer
systemctl enable --now tailscale-watchdog.timer
systemctl start tailscale-watchdog.service
systemctl list-timers --all --no-pager | grep tailscale-watchdog
