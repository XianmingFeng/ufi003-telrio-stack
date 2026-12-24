set -eu
test "$(hostname)" = "${TARGET_HOST:-example-node}"
test ! -e /etc/ufi-led/dark
ufi-ledctl off
trap 'ufi-ledctl on' EXIT
sleep 1
ufi-ledctl status
for led in blue: green:wan red:; do test "$(cat /sys/class/leds/$led/brightness)" = 0; done
echo "Night mode verified"
ufi-ledctl on
trap - EXIT
sleep 1
ufi-ledctl demo
sleep 0.15
for n in $(seq 1 142); do
 read tick _ </proc/uptime
 read b </sys/class/leds/blue:/brightness
 read g </sys/class/leds/green:wan/brightness
 read r </sys/class/leds/red:/brightness
 { read nt; read ct; read night; read demo; } < /run/ufi-led/status
 echo "$tick $nt $ct $demo $b$g$r"
 sleep 0.18
done
sleep 1
ufi-ledctl status
