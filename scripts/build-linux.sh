#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
if [[ "$(go env GOOS)/$(go env GOARCH)" != linux/amd64 ]]; then
    echo 'The official Linux scrcpy package requires linux/amd64.' >&2
    exit 1
fi
prefix="$root/.native/linux/rdp/install"
if [[ ! -f "$prefix/lib/libfreerdp3.so.3" || scripts/build-freerdp-linux.sh -nt "$prefix/LICENSE" || patches/freerdp-3.33.0-decoder.patch -nt "$prefix/LICENSE" ]]; then
    scripts/build-freerdp-linux.sh
fi
export PKG_CONFIG_PATH="$prefix/lib/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
export LD_LIBRARY_PATH="$prefix/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
onix_version="$(go list -m -f '{{.Version}}' github.com/onix-engine/onix)"
go run "github.com/onix-engine/onix/editor/cmd/onix@$onix_version" build -platform linux -mode release "$root"
out="$root/dist/linux"
archive=onrdp-linux-amd64.tar.gz
stage="$(mktemp -d "$out/.bundle.XXXXXX")"
trap 'rm -rf "$stage"' EXIT
mv "$out/$archive" "$stage/$archive"
tar -xzf "$stage/$archive" -C "$stage"
go run ./scripts/check-resources.go "$stage/onrdp/resources"
# Keep the FreeRDP libraries private to the portable package and .deb.
install -d "$stage/onrdp/lib" "$stage/onrdp/NativeLicenses/freerdp"
for lib in libfreerdp3.so.3 libfreerdp-client3.so.3 libwinpr3.so.3; do
    install -m755 "$prefix/lib/$lib" "$stage/onrdp/lib/$lib"
    patchelf --set-rpath '$ORIGIN' "$stage/onrdp/lib/$lib"
done
patchelf --set-rpath '$ORIGIN/lib' "$stage/onrdp/onrdp"
install -m644 "$prefix/LICENSE" patches/freerdp-3.33.0-decoder.patch scripts/build-freerdp-linux.sh \
    "$stage/onrdp/NativeLicenses/freerdp/"
"${CC:-cc}" -O2 -fPIC -shared -Wl,-z,defs -o "$stage/onrdp/lib/libonrdp-encoder.so" \
    native/relay/encoder.c -lavcodec -lavutil -lswscale
python3 scripts/bundle-scrcpy.py linux-x86_64 "$stage/onrdp"
python3 scripts/bundle-rustdesk.py linux-amd64 "$stage/onrdp"
tar -C "$stage" -czf "$stage/$archive" onrdp
mv "$stage/$archive" "$out/$archive"
(cd "$out" && sha256sum "$archive" > SHA256SUMS)
echo "$out/$archive"
