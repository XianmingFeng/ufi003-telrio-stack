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

## `telrio-hub-multi-cli.patch`（单 Hub 多节点）

Target: Telrio v0.1.4, `crates/telrio-hub/src/hub.rs`, function `client_connected()`.

Upstream Hub keeps one owner per `ClientSlot` (`Mobile` / `Desktop` / `Cli`); a second automatic client with a different `client_id` in the same slot is turned away with `SessionReplaced`. That allows only one `ufi-bridge` (which connects as `ClientPlatform::Cli`) per Hub. The patch makes `ClientSlot::Cli` shared: the persisted slot-owner check and the cross-client conflict replacement are skipped for `Cli` only, while reconnecting with the same `client_id` still replaces the earlier session. `Mobile` and `Desktop` behaviour is unchanged. With this patch several nodes' bridges can stay connected to one Hub at the same time, each using its own `<node>-local-led-v1` client id.

Verified on 2026-12-30 against v0.1.4: 24 hub lib tests pass; two `ufi-bridge` processes (local and over Tailscale) stayed connected concurrently (`connected=true`, `replaced=false`). Patched ARM64 musl hub: 5,104,584 bytes, SHA-256 `4a005e926860bb4377f48992ea2ea1f866b27fec559e0da81dfdd116d3aa73eb` (official v0.1.4 hub: 5,092,992 bytes, `a075daf497ef78168572a285e10d0ec3e11732308aca71de07210125a28a1aec`).

## 自动打补丁与构建：`build-telrio.sh`

`sh patches/build-telrio.sh <tag> [hub|node|both] [outdir]` downloads the upstream source tarball for `<tag>` (or uses `TELRIO_SOURCE=/path/file.tar.gz`), applies every `patches/telrio-*.patch` in turn, cross-compiles `telrio-hub` and/or `telrio-node` for `aarch64-unknown-linux-musl`, and writes the binaries plus `SHA256SUMS` into `outdir` (default `./telrio-build-<tag>`). The extracted source tree is kept under `$TMPDIR` for inspection.

```sh
export CARGO_HOME=.../work/ufi-led/cargo
export PATH=.../work/ufi-led/rustup/toolchains/stable-aarch64-apple-darwin/bin:$PATH
sh patches/build-telrio.sh v0.1.5 both
```

Each patch is tried cleanly first, then with fuzz 3; if a patch no longer applies the script stops with `PATCH FAILED` and names the patch and kept source tree, so update the patch against the new upstream source and re-run. Running the script for v0.1.4 reproduces the deployed binaries byte for byte (hub `4a005e92…`, node `6ffd7804…`).

Do not use the Telrio app's in-app Hub/Node upgrade on these sticks: it installs official packages and would drop both patches. After a new upstream release, rebuild with the script and replace the binaries manually.
