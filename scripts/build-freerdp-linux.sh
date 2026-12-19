#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
work="$root/.native/linux/rdp"
version=3.33.0
prefix="$work/install"
patchfile="$root/patches/freerdp-$version-decoder.patch"
archive="$work/FreeRDP-$version.tar.gz"
mkdir -p "$work"
if [[ ! -s "$archive" ]]; then
    curl -fL --retry 3 "https://codeload.github.com/FreeRDP/FreeRDP/tar.gz/refs/tags/$version" -o "$archive"
fi
echo "3b5e7733e667ad66f54e0db51d952268c9d08b2e71a4fade44c716ab29dd5657  $archive" | sha256sum -c -
src="$work/src-$version"
if ! cmp -s "$patchfile" "$src/.patch"; then
    mkdir -p "$src"
    tar -xzf "$archive" -C "$src" --strip-components=1
    patch -d "$src" -p1 < "$patchfile"
    cp "$patchfile" "$src/.patch"
fi
cmake -S "$src" -B "$work/build-$version" -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_INSTALL_PREFIX="$prefix" -DCMAKE_INSTALL_LIBDIR=lib \
  -DUSE_VERSION_FROM_GIT_TAG=OFF -DBUILD_SHARED_LIBS=ON \
  -DWITH_CLIENT=OFF -DWITH_SERVER=OFF -DWITH_SAMPLE=OFF \
  -DWITH_WINPR_TOOLS=OFF -DWITH_MANPAGES=OFF -DWITH_X11=OFF -DWITH_WAYLAND=OFF \
  -DWITH_KRB5=OFF -DWITH_AAD=OFF -DWITH_JSON_DISABLED=ON \
  -DWITH_FUSE=OFF -DWITH_CUPS=OFF -DWITH_PCSC=OFF -DWITH_SMARTCARD_PCSC=OFF \
  -DCHANNEL_URBDRC=OFF -DCHANNEL_TSMF=OFF -DCHANNEL_RDPECAM=OFF -DCHANNEL_WEBAUTHN=OFF \
  -DWITH_FFMPEG=ON -DWITH_VIDEO_FFMPEG=ON -DWITH_FFMPEG_HWACCEL=ON \
  -DWITH_DSP_FFMPEG=OFF -DWITH_SWSCALE=ON -DWITH_OPENH264=OFF "$@"
cmake --build "$work/build-$version" --parallel "${CMAKE_BUILD_PARALLEL_LEVEL:-4}"
cmake --install "$work/build-$version"
install -Dm644 "$src/LICENSE" "$prefix/LICENSE"
