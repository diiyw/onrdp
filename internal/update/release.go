// Package update downloads verified installers from the public OnRDP releases.
package update

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	latestReleaseURL = "https://api.github.com/repos/diiyw/onrdp/releases/latest"
	releaseAssetBase = "https://github.com/diiyw/onrdp/releases/download/"
	maxInstallerSize = 512 << 20
)

//go:embed version.txt
var buildVersion string

var stableVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// CurrentVersion is stamped into official binaries by the release workflow.
func CurrentVersion() string { return strings.TrimSpace(buildVersion) }

type Client struct {
	http *http.Client
	name string
}

// New returns nil for development builds and platforms without an official installer.
func New() *Client {
	if CurrentVersion() == "0.0.0" {
		return nil
	}
	name := installerName(runtime.GOOS, runtime.GOARCH)
	if name == "" {
		return nil
	}
	return &Client{name: name, http: &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) >= 10 {
				return errors.New("invalid release redirect")
			}
			return nil
		},
	}}
}

func installerName(goos, arch string) string {
	switch goos + "/" + arch {
	case "linux/amd64":
		return "onrdp-linux-amd64.deb"
	case "windows/amd64":
		return "onrdp-windows-amd64-setup.exe"
	case "darwin/amd64", "darwin/arm64":
		return "OnRDP-macos-" + arch + ".dmg"
	default:
		return ""
	}
}

type release struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name   string `json:"name"`
		State  string `json:"state"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

type Installer struct {
	Version string
	path    string
	size    int64
	digest  [sha256.Size]byte
}

// Fetch downloads the latest stable update, or returns nil when up to date.
func (c *Client) Fetch(ctx context.Context, current string, downloading func(string)) (*Installer, error) {
	ctxCheck, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := c.get(ctxCheck, latestReleaseURL, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub releases: %s", resp.Status)
	}
	var latest release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&latest); err != nil {
		return nil, fmt.Errorf("read latest release: %w", err)
	}
	if latest.Draft || latest.Prerelease {
		return nil, nil
	}
	version, tagged := strings.CutPrefix(latest.Tag, "v")
	if !tagged || !stableVersion.MatchString(version) || !stableVersion.MatchString(current) {
		return nil, fmt.Errorf("invalid update versions %q and %q", current, latest.Tag)
	}
	if !newer(version, current) {
		return nil, nil
	}
	installer, err := c.selectInstaller(latest, version)
	if err != nil {
		return nil, err
	}
	downloading(version)
	if err := c.download(ctx, installer, releaseAssetBase+latest.Tag+"/"+c.name); err != nil {
		return nil, err
	}
	return installer, nil
}

func newer(latest, current string) bool {
	installed := strings.Split(current, ".")
	for i, part := range strings.Split(latest, ".") {
		if len(part) != len(installed[i]) {
			return len(part) > len(installed[i])
		}
		if part != installed[i] {
			return part > installed[i]
		}
	}
	return false
}

func (c *Client) selectInstaller(latest release, version string) (*Installer, error) {
	for _, asset := range latest.Assets {
		if asset.Name != c.name || asset.State != "uploaded" {
			continue
		}
		digest, ok := strings.CutPrefix(asset.Digest, "sha256:")
		decoded, err := hex.DecodeString(digest)
		if !ok || err != nil || len(decoded) != sha256.Size || asset.Size < 1 || asset.Size > maxInstallerSize {
			return nil, errors.New("invalid release installer checksum or size")
		}
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, err
		}
		path := filepath.Join(cache, "onrdp", "updates", version, c.name)
		return &Installer{Version: version, path: path, size: asset.Size, digest: [sha256.Size]byte(decoded)}, nil
	}
	return nil, fmt.Errorf("release %s is missing %s", latest.Tag, c.name)
}

func (c *Client) get(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "OnRDP/"+CurrentVersion())
	return c.http.Do(req)
}

func (c *Client) download(ctx context.Context, installer *Installer, url string) error {
	if err := installer.verify(); err == nil {
		return nil
	}
	dir := filepath.Dir(installer.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	resp, err := c.get(ctx, url, "application/octet-stream")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub installer download: %s", resp.Status)
	}
	file, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = installer.verifyCopy(file, resp.Body)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), installer.path)
}

func (i *Installer) verify() error {
	info, err := os.Lstat(i.path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != i.size {
		return errors.New("invalid cached installer file")
	}
	file, err := os.Open(i.path)
	if err != nil {
		return err
	}
	defer file.Close()
	return i.verifyCopy(io.Discard, file)
}

func (i *Installer) verifyCopy(dst io.Writer, src io.Reader) error {
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(src, i.size+1))
	if err != nil {
		return err
	}
	if size != i.size || [sha256.Size]byte(hash.Sum(nil)) != i.digest {
		return errors.New("installer checksum or size mismatch")
	}
	return nil
}

// Open rechecks the cached file before handing it to the platform installer.
func (i *Installer) Open(ctx context.Context) error {
	if err := i.verify(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return openInstaller(i.path)
}
