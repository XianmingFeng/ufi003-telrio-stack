#!/bin/sh
set -eu
umask 077
cd /root/ufi-led-stage
test "$(hostname)" = "${TARGET_HOST:-example-node}"
grep -aq UFI003 /proc/device-tree/model
test ! -e /etc/systemd/system/ufi-led.service
test ! -e /usr/local/sbin/ufi-ledctl
test ! -e /usr/local/lib/ufi-led
test -r /etc/telrio/hub.env
sha256sum -c SHA256SUMS
./ufi-led --test
install -d -m 0755 /usr/local/lib/ufi-led
install -d -m 0700 /etc/ufi-led
install -m 0755 ufi-led /usr/local/lib/ufi-led/ufi-led
install -m 0755 ufi-ledctl /usr/local/sbin/ufi-ledctl
install -m 0644 ufi-led.service /etc/systemd/system/ufi-led.service
systemctl daemon-reload
systemd-analyze verify /etc/systemd/system/ufi-led.service
systemctl start ufi-led.service
sleep 6
ufi-ledctl status
