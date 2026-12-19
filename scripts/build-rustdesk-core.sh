#!/usr/bin/env bash
# Run from the OnRDP checkout or from the packaged NativeLicenses/rustdesk tree.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
revision=95cca3f661f635b3cc85c04935fe8d96d8f432ef
cache="$root/.native/rustdesk"
source_dir="${RUSTDESK_SOURCE:-$cache/upstream}"
mkdir -p "$cache"
if [[ ! -d "$source_dir" ]]; then
    git init "$source_dir"
    git -C "$source_dir" fetch --depth 1 https://github.com/rustdesk/rustdesk.git "$revision"
    git -C "$source_dir" checkout --detach FETCH_HEAD
    git -C "$source_dir" submodule update --init --depth 1 libs/hbb_common
fi
# Export only pinned files. Never patch or reset the caller's working tree.
common="$(git -C "$source_dir" rev-parse "$revision:libs/hbb_common")"
work="$(mktemp -d "$cache/.build.XXXXXX")"
trap 'rm -rf "$work"' EXIT
git -C "$source_dir" archive "$revision" | tar -C "$work" -xf -
mkdir -p "$work/libs/hbb_common"
git -C "$source_dir/libs/hbb_common" archive "$common" | tar -C "$work/libs/hbb_common" -xf -
cd "$work"
patch -p1 < "$root/patches/rustdesk-1.5.3-video.patch"
cp "$root/native/rustdesk/bridge.rs" src/bridge_generated.rs
cp "$root/native/rustdesk/video.rs" src/onrdp_video.rs
# Ubuntu 24.04 provides libyuv-dev without pkg-config metadata.
if ! pkg-config --exists libyuv; then
    printf '%s\n' 'Name: libyuv' 'Description: libyuv' 'Version: 1.0' \
        'Libs: -lyuv' 'Cflags: -I/usr/include' > libyuv.pc
    export PKG_CONFIG_PATH="$work:${PKG_CONFIG_PATH:-}"
fi
export SODIUM_USE_PKG_CONFIG=1 CARGO_TARGET_DIR="$cache/target"
# Keep peak memory below the upstream single-unit LTO build.
export CARGO_PROFILE_RELEASE_LTO=false CARGO_PROFILE_RELEASE_CODEGEN_UNITS=16
cargo rustc --locked --release --lib --crate-type cdylib --features flutter,linux-pkg-config
install -Dm755 "$CARGO_TARGET_DIR/release/liblibrustdesk.so" "$cache/linux-$(uname -m)/librustdesk.so"
