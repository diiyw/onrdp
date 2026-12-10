package scrcpy

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"image"
	"image/draw"
	"image/png"
	"regexp"
	"slices"
	"strings"
	"time"
)

//go:generate sh appinfo/build.sh
//go:embed appinfo/appinfo.dex
var appInfoDEX []byte

type AppInfo struct {
	Label string
	Icon  *image.RGBA
}

var packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]*$`)

// AppDetails asks PackageManager for the device's localized label and drawable.
// The small helper runs once per batch without installing an application.
func (t Tools) AppDetails(ctx context.Context, serial string, packages []string) map[string]AppInfo {
	var args []string
	for _, pkg := range packages {
		if packageName.MatchString(pkg) {
			args = append(args, pkg)
		}
	}
	if len(args) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	const query = `dir=$(mktemp -d /data/local/tmp/onrdp-icons.XXXXXX) || exit 1
trap 'rm -rf "$dir"' EXIT
dex="$dir/apps.dex"
cat > "$dex" && chmod 400 "$dex" && CLASSPATH="$dex" app_process / onrdp.AppInfo `
	cmd := t.command(ctx, "-s", serial, "shell", "-T", query+strings.Join(args, " "))
	cmd.Stdin = bytes.NewReader(appInfoDEX)
	output, err := cmd.Output()
	if err != nil {
		return nil
	}
	result := make(map[string]AppInfo)
	lines := bufio.NewScanner(bytes.NewReader(output))
	for lines.Scan() {
		var row struct {
			Package, Label string
			Icon           []byte
		}
		if json.Unmarshal(lines.Bytes(), &row) != nil || !slices.Contains(args, row.Package) || row.Label == "" {
			continue
		}
		info := AppInfo{Label: row.Label}
		if config, err := png.DecodeConfig(bytes.NewReader(row.Icon)); err == nil && config.Width == 48 && config.Height == 48 {
			if src, err := png.Decode(bytes.NewReader(row.Icon)); err == nil {
				info.Icon = image.NewRGBA(src.Bounds())
				draw.Draw(info.Icon, src.Bounds(), src, image.Point{}, draw.Src)
			}
		}
		result[row.Package] = info
	}
	return result
}
