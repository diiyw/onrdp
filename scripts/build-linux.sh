#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
if [[ "$(go env GOOS)/$(go env GOARCH)" != linux/amd64 ]]; then
    echo 'The official Linux scrcpy package requires linux/amd64.' >&2
    exit 1
fi
onix_version="$(go list -m -f '{{.Version}}' github.com/onix-engine/onix)"
go run "github.com/onix-engine/onix/editor/cmd/onix@$onix_version" build -platform linux -mode release "$root"
out="$root/dist/linux"
archive=onrdp-linux-amd64.tar.gz
stage="$(mktemp -d "$out/.bundle.XXXXXX")"
trap 'rm -rf "$stage"' EXIT
mv "$out/$archive" "$stage/$archive"
tar -xzf "$stage/$archive" -C "$stage"
go run ./scripts/check-resources.go "$stage/onrdp/resources"
python3 scripts/bundle-scrcpy.py linux-x86_64 "$stage/onrdp"
python3 scripts/bundle-rustdesk.py linux-amd64 "$stage/onrdp"
tar -C "$stage" -czf "$stage/$archive" onrdp
mv "$stage/$archive" "$out/$archive"
(cd "$out" && sha256sum "$archive" > SHA256SUMS)
echo "$out/$archive"
