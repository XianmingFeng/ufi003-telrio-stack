#!/bin/sh
# Download an upstream Telrio release source tree, apply every patches/telrio-*.patch,
# and build the patched aarch64-unknown-linux-musl binaries.
#
# Usage: sh patches/build-telrio.sh <tag> [hub|node|both] [outdir]
#   e.g. sh patches/build-telrio.sh v0.1.4 both
#   e.g. TELRIO_SOURCE=/path/telrio-v0.1.5.tar.gz sh patches/build-telrio.sh v0.1.5 hub
#
# Needs: curl, tar, patch, cargo (Rust toolchain), target aarch64-unknown-linux-musl,
#        rust-lld (or CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER).
# The extracted source directory is kept under $TMPDIR for inspection (never deleted).
set -eu

here=$(cd "$(dirname "$0")" && pwd)
tag=${1:?usage: build-telrio.sh <tag> [hub|node|both] [outdir]}
what=${2:-both}
case "$what" in hub|node|both) ;; *) echo "unknown component: $what (use hub, node or both)" >&2; exit 2;; esac
out=${3:-"$PWD/telrio-build-$tag"}
linker=${CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER:-rust-lld}
export CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=$linker

work=$(mktemp -d "${TMPDIR:-/tmp}/telrio-build-$tag.XXXXXX")
tarball="$work/src.tar.gz"
if [ -n "${TELRIO_SOURCE:-}" ]; then
  src=$TELRIO_SOURCE
else
  url="https://github.com/xinvexo/telrio/archive/refs/tags/$tag.tar.gz"
  echo "downloading $url"
  curl -fsSL -o "$tarball" "$url"
  src=$tarball
fi

case "$src" in
  *.tar.gz|*.tgz) tar -xzf "$src" -C "$work" ;;
  *.tar) tar -xf "$src" -C "$work" ;;
  *) echo "TELRIO_SOURCE must be a .tar.gz/.tgz/.tar archive: $src" >&2; exit 2 ;;
esac

srcdir=$(find "$work" -mindepth 1 -maxdepth 1 -type d | head -n 1)
if [ -z "$srcdir" ] || [ ! -f "$srcdir/Cargo.toml" ]; then
  echo "extracted source tree not found in $work" >&2
  exit 1
fi
echo "source: $srcdir"

for p in "$here"/telrio-*.patch; do
  [ -f "$p" ] || continue
  echo "applying $(basename "$p")"
  if (cd "$srcdir" && patch -p1 --forward --batch --dry-run -s < "$p" >/dev/null 2>&1); then
    (cd "$srcdir" && patch -p1 --forward --batch -s < "$p")
  elif (cd "$srcdir" && patch -p1 --forward --batch -F 3 --dry-run -s < "$p" >/dev/null 2>&1); then
    echo "  clean context failed; applying with fuzz 3" >&2
    (cd "$srcdir" && patch -p1 --forward --batch -F 3 -s < "$p")
  else
    echo "PATCH FAILED: $(basename "$p") does not apply to $tag." >&2
    echo "Update the patch against the new upstream source in $srcdir, then re-run." >&2
    exit 1
  fi
done

mkdir -p "$out"
built=""
build() {
  name=$1 pkg=$2 bin=$3
  echo "building $bin ($pkg) for aarch64-unknown-linux-musl..."
  (cd "$srcdir" && cargo build --release --locked -p "$pkg" --bin "$bin" --target aarch64-unknown-linux-musl)
  cp "$srcdir/target/aarch64-unknown-linux-musl/release/$bin" "$out/$name"
  chmod 755 "$out/$name"
  built="$built $name"
}

case "$what" in
  hub) build telrio-hub telrio-hub telrio-hub ;;
  node) build telrio-node telrio-node telrio-node ;;
  both) build telrio-hub telrio-hub telrio-hub; build telrio-node telrio-node telrio-node ;;
esac

cd "$out"
if command -v shasum >/dev/null 2>&1; then
  # shellcheck disable=SC2086
  shasum -a 256 $built > SHA256SUMS
else
  # shellcheck disable=SC2086
  sha256sum $built > SHA256SUMS
fi
echo "built into $out"
cat SHA256SUMS
echo "source tree kept: $srcdir"
