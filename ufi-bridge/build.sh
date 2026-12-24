#!/bin/sh
set -eu
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=${CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER:-rust-lld}
export CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER
cargo build --release --locked --target aarch64-unknown-linux-musl
cp target/aarch64-unknown-linux-musl/release/ufi-bridge ./ufi-bridge
shasum -a 256 ufi-bridge > BRIDGE.SHA
