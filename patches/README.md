# Telrio Node cold-boot radio fix

Target: Telrio v0.1.3, `crates/telrio-node/src/ims/sim.rs`, function `probe_radio()`.

## Problem

UFI003_CT reports `+CFUN: 4` (QMI DMS mode 1, low-power / flight state) after a cold power-up. Telrio v0.1.3 only recovers `Radio::Off` (`CFUN=0` / QMI DMS offline) when `flight_mode` is persisted as `false`; `Radio::Flight` is treated as a flight mode set by someone else and left for the runtime `watch()` two-look confirmation. On a cold boot the radio therefore stays off, `reconcile_radio` clears `home_volte` and switches the line to VoWiFi, and the roaming SIM's ePDG hostname resolves to `127.0.0.1`, so IKEv2 retries end in `Connection refused (os error 111)` indefinitely.

## Change

- When `!asked` (Telrio has `flight_mode=false` persisted), treat both `Radio::Off` and `Radio::Flight` as recoverable cold-boot states: call `bb.set_radio(true)` and return `Radio::On`.
- Keep `asked=true` (flight mode chosen through Telrio) respected.
- Keep the runtime external-flight-mode `watch()` two-look logic unchanged.
- Add test `cold_power_up_flight_mode_is_turned_on_unless_asked`; adjust `a_radio_level_the_modem_passes_through_is_not_taken_for_flight_mode` to start from `RADIO_ON`.

The patch uses `a/` and `b/` relative paths and applies from the root of the Telrio source tree:

```sh
patch -p1 < patches/telrio-node-probe-radio.patch
cargo test -p telrio-node --lib
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld \
  cargo build --release --locked -p telrio-node --bin telrio-node --target aarch64-unknown-linux-musl
```

Verified on 2026-12-24 against v0.1.3: 92 lib tests pass; ARM64 musl binary is 4,110,456 bytes, SHA-256 `523fb8201e7273c1f9077979d43585a9eabb984e3baeff182c648296d9bd548e` (upstream v0.1.3 binary is 4,104,848 bytes, `647ad3eb…e041c`).

Also applies cleanly to v0.1.4 (verified 2026-12-30): 99 lib tests pass; the v0.1.4 ARM64 musl binary built from the patched tree is 4,425,376 bytes, SHA-256 `6ffd78045db2acad11f3589274d50364d2e86784bc34c3609ed31fba4235884a` (upstream v0.1.4 is 4,418,992 bytes, `99ea5ee03aa79a7a573e6e2701e34fb30b6555ffcd8f1be1ce11164f9db6084f`).

## Deployment and rollback

The device in the original project was validated by:

```sh
systemctl stop telrio-node
/usr/local/bin/telrio-node at "AT+CFUN=4"     # simulate the cold-boot state
/usr/local/bin/telrio-node at "AT+CFUN?"      # expect "+CFUN: 4"
install -m 755 telrio-node.new /usr/local/bin/telrio-node
systemctl start telrio-node
```

With the patched binary, `live.json` starts with `flight:false, mode:volte`; within about 10 seconds the log shows `IMS bearer up on wwan1` and `registered via … over VoLTE`, with `NRestarts=0`. Keep the upstream binary as `/root/telrio-node.pre-probe-fix.bak` (and `engine-state.json` copy) for rollback:

```sh
cp -p /root/telrio-node.pre-probe-fix.bak /usr/local/bin/telrio-node
systemctl restart telrio-node
```

The deployed binary in the original project was built at an earlier filesystem path; rebuilding from a different directory changes embedded source paths and therefore the binary SHA-256. The source-level behavior is identical.
