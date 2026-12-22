// Package store persists the address book and credentials in an authenticated
// vault so a stolen file cannot be read or silently rewritten.
package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"onrdp/internal/authenticator"
	"onrdp/internal/i18n"
	"onrdp/internal/rustdesk"
	"onrdp/internal/scrcpy"
)

const (
	Android  = "android"
	RustDesk = "rustdesk"
	VNC      = "vnc"
	SSH      = "ssh"
)

// Host is one saved device. Credentials live in the same encrypted blob as the
// rest of the record, never in a separate plaintext field.
type Host struct {
	ID          string `json:"id"`
	Protocol    string `json:"protocol,omitempty"` // Empty for existing RDP records.
	Wireless    bool   `json:"wireless,omitempty"` // Address is an ADB TCP endpoint instead of a serial.
	Name        string `json:"name"`
	Address     string `json:"address"`
	User        string `json:"user"`
	Domain      string `json:"domain,omitempty"`
	Password    string `json:"password,omitempty"`
	Group       string `json:"group,omitempty"`
	Port        int    `json:"port"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Quality     string `json:"quality,omitempty"`
	Clipboard   bool   `json:"clipboard"`
	ConsoleMode bool   `json:"consoleMode"`
	// DynamicSize is retained for compatibility; windows only scale locally.
	DynamicSize bool `json:"dynamicSize"`

	RDPBitmapOnly    bool                  `json:"rdpBitmapOnly,omitempty"`
	RDPEffects       string                `json:"rdpEffects,omitempty"`
	VNCPreferRaw     bool                  `json:"vncPreferRaw,omitempty"`
	VNCUpdateRate    int                   `json:"vncUpdateRate,omitempty"`
	AndroidVideo     scrcpy.VideoOptions   `json:"androidVideo,omitzero"`
	SSHJump          SSHJump               `json:"sshJump,omitzero"`
	SSHKeyPath       string                `json:"sshKeyPath,omitempty"`
	SSHAuthenticator string                `json:"sshAuthenticator,omitempty"`
	SSHAutoFill      bool                  `json:"sshAutoFill,omitempty"`
	SSHAutoSubmit    bool                  `json:"sshAutoSubmit,omitempty"`
	RustDeskNetwork  rustdesk.Network      `json:"rustdeskNetwork,omitzero"`
	RustDeskQuality  rustdesk.VideoQuality `json:"rustdeskQuality,omitzero"`
}

// SSHJump holds the credentials for the forwarding server, independently of the target.
type SSHJump struct {
	Address  string `json:"address"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	KeyPath  string `json:"keyPath,omitempty"`
}

func (h Host) SupportsSSHJump() bool {
	switch h.Protocol {
	case "", "rdp", VNC, SSH:
		return true
	}
	return false
}

// NewID returns a random identifier for a freshly created host.
func NewID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Endpoint is the host:port pair a socket connects to.
func (h Host) Endpoint() string { return net.JoinHostPort(h.Address, strconv.Itoa(h.Port)) }

// Resolution reports the session size, falling back to the app default.
func (h Host) Resolution() (int, int) {
	width, height := h.Width, h.Height
	if width <= 0 || height <= 0 {
		width, height = 1600, 900
	}
	return width, height
}

// Validate reports the first field that cannot produce a connection.
func (h Host) Validate() error {
	if j := h.SSHJump; j != (SSHJump{}) {
		if !h.SupportsSSHJump() || strings.TrimSpace(j.Address) == "" || strings.TrimSpace(j.User) == "" ||
			strings.ContainsAny(j.User, "\r\n\x00") || !validHostAddress(j.Address) ||
			j.Port < 1 || j.Port > 65535 || (j.KeyPath == "" && j.Password == "") {
			return i18n.NewError("请检查 SSH 跳板机的地址、端口、用户名和凭据")
		}
	}
	switch h.Protocol {
	case RustDesk:
		if strings.TrimSpace(h.Name) == "" {
			return i18n.NewError("请填写主机名称")
		}
		_, err := h.RustDeskNetwork.Target(h.Address)
		return err
	case Android:
		if strings.TrimSpace(h.Name) == "" || h.Address == "" || strings.ContainsAny(h.Address, " \t\r\n\x00") {
			return ErrAndroidAddress
		}
		if h.Wireless {
			if _, err := scrcpy.Endpoint(h.Address); err != nil {
				return err
			}
		}
		return h.AndroidVideo.Validate()
	case SSH, VNC:
		if strings.TrimSpace(h.Name) == "" || strings.TrimSpace(h.Address) == "" {
			return i18n.NewError("请填写名称和主机地址")
		}
		if h.Port < 1 || h.Port > 65535 {
			return ErrPortRange
		}
		if !validHostAddress(h.Address) {
			return i18n.NewError("主机地址格式不正确")
		}
		if h.Protocol == SSH {
			if strings.TrimSpace(h.User) == "" || strings.ContainsAny(h.User, "\r\n\x00") {
				return ErrFieldMissing
			}
			if h.SSHKeyPath == "" && h.Password == "" && h.SSHAuthenticator == "" {
				return i18n.NewError("请填写 SSH 密码或私钥路径")
			}
		}
		return nil
	}
	if strings.TrimSpace(h.Name) == "" || strings.TrimSpace(h.Address) == "" || strings.TrimSpace(h.User) == "" {
		return ErrFieldMissing
	}
	if h.Port < 1 || h.Port > 65535 {
		return ErrPortRange
	}
	if strings.ContainsAny(h.Address, " /\t\r\n") || strings.ContainsAny(h.User, "\r\n") {
		return ErrFieldFormat
	}
	if h.Password == "" {
		return ErrPasswordMissing
	}
	return nil
}

func validHostAddress(address string) bool {
	return !strings.ContainsAny(address, " /\t\r\n\x00[]") && (!strings.Contains(address, ":") || validIPv6(address))
}

func validIPv6(address string) bool {
	ip, err := netip.ParseAddr(address)
	return err == nil && ip.Is6()
}

var (
	ErrAndroidAddress  = i18n.NewError("请填写名称和 ADB 地址或设备序列号")
	ErrFieldMissing    = errors.New("请填写名称、地址和用户名")
	ErrPortRange       = errors.New("端口必须介于 1 和 65535 之间")
	ErrFieldFormat     = errors.New("地址或用户名格式不正确")
	ErrPasswordMissing = errors.New("请输入远程桌面密码")
	ErrVaultUnreadable = errors.New("无法识别凭据库")
	ErrVaultCorrupt    = errors.New("凭据库校验失败，未覆盖原文件")
)

const MaxSSHScrollbackLines = 5000

// Settings are app-wide preferences, kept in the same vault as the hosts.
type Settings struct {
	MuteAudio          bool          `json:"muteAudio,omitempty"`
	DarkTheme          bool          `json:"darkTheme,omitempty"`
	Language           string        `json:"language,omitempty"`
	Reconnect          bool          `json:"reconnect"`
	Clipboard          bool          `json:"clipboard"`
	SSHOTPPrompts      string        `json:"sshOTPPrompts,omitempty"`
	SSHScrollbackLines int           `json:"sshScrollbackLines"`
	MCP                MCPSettings   `json:"mcp,omitzero"`
	Relay              RelaySettings `json:"relay,omitzero"`
	RelayPeer          RelayPeer     `json:"relayPeer,omitzero"`
	// FitToWindow is retained for compatibility; the full frame always fits.
	FitToWindow bool `json:"fitToWindow"`
}

// MCPSettings stores the listener configuration and access token in the vault.
type MCPSettings struct {
	IP      string `json:"ip,omitempty"`
	Port    int    `json:"port,omitempty"`
	Token   string `json:"token,omitempty"`
	Enabled bool   `json:"enabled,omitempty"`
}

// Data is the decrypted vault payload.
type Data struct {
	Hosts                    []Host   `json:"hosts"`
	Groups                   []string `json:"groups,omitempty"`
	Settings                 Settings `json:"settings"`
	RetiredSSHAuthenticators []string `json:"retiredSSHAuthenticators,omitempty"`
}

// Vault owns the decrypted data and serializes writes to the backing file.
type Vault struct {
	aead cipher.AEAD
	path string
	mu   sync.Mutex
	data Data
}

var header = []byte("ONRDP\x01")

// Open decrypts the vault in dir with key, creating it when absent. A vault that
// fails authentication is reported rather than overwritten.
func Open(dir string, key []byte) (*Vault, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	v := &Vault{path: filepath.Join(dir, "vault.bin"), aead: aead, data: defaultData()}
	raw, err := os.ReadFile(v.path)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	nonceSize := aead.NonceSize()
	if len(raw) < len(header)+nonceSize || string(raw[:len(header)]) != string(header) {
		return nil, ErrVaultUnreadable
	}
	nonce := raw[len(header) : len(header)+nonceSize]
	plain, err := aead.Open(nil, nonce, raw[len(header)+nonceSize:], header)
	if err != nil {
		return nil, ErrVaultCorrupt
	}
	if err = json.Unmarshal(plain, &v.data); err != nil {
		return nil, err
	}
	v.data.Settings.SSHScrollbackLines = boundedSSHScrollback(v.data.Settings.SSHScrollbackLines)
	v.removeRetiredSSHAuthenticators()
	return v, nil
}

func defaultData() Data {
	return Data{Settings: Settings{Reconnect: true, Clipboard: true, FitToWindow: true, SSHScrollbackLines: MaxSSHScrollbackLines}}
}

func boundedSSHScrollback(lines int) int {
	if lines == 0 {
		return MaxSSHScrollbackLines
	}
	return min(max(lines, 1), MaxSSHScrollbackLines)
}

// Snapshot returns a copy so callers can render without holding the lock.
func (v *Vault) Snapshot() Data {
	v.mu.Lock()
	defer v.mu.Unlock()
	return Data{Hosts: slices.Clone(v.data.Hosts), Groups: slices.Clone(v.data.Groups), Settings: v.data.Settings}
}

// Settings returns the current preferences.
func (v *Vault) Settings() Settings {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.data.Settings
}

// SaveSettings persists preferences and returns once the file is durable.
func (v *Vault) SaveSettings(settings Settings) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	settings.SSHScrollbackLines = boundedSSHScrollback(settings.SSHScrollbackLines)
	previous := v.data.Settings
	v.data.Settings = settings
	if err := v.writeLocked(); err != nil {
		v.data.Settings = previous
		return err
	}
	return nil
}

// SaveHost inserts or replaces one record, keyed by ID.
func (v *Vault) SaveHost(host Host) error {
	return v.SaveHostWithSSHAuthenticator(host, nil)
}

// SaveHostWithSSHAuthenticator commits a replacement credential only after it
// has been saved to the system keyring. A nil token keeps the existing
// credential when the record still references it for the same SSH account.
func (v *Vault) SaveHostWithSSHAuthenticator(host Host, token *authenticator.Token) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	index := slices.IndexFunc(v.data.Hosts, func(h Host) bool { return h.ID == host.ID })
	var previous Host
	if index >= 0 {
		previous = v.data.Hosts[index]
	}
	if !host.SameSSHAccount(previous) || host.SSHAuthenticator != previous.SSHAuthenticator {
		host.SSHAuthenticator = ""
	}
	if token != nil && host.Protocol == SSH {
		host.SSHAuthenticator = NewID()
	}
	if host.SSHAuthenticator == "" {
		host.SSHAutoFill = false
		host.SSHAutoSubmit = false
	}
	if err := host.Validate(); err != nil {
		return err
	}
	if token != nil && host.Protocol == SSH {
		if err := saveSSHAuthenticator(host.SSHAuthenticator, *token); err != nil {
			return err
		}
	}
	before := v.data
	v.data.Hosts = slices.Clone(before.Hosts)
	if index >= 0 {
		v.data.Hosts[index] = host
	} else {
		v.data.Hosts = append(v.data.Hosts, host)
	}
	if previous.SSHAuthenticator != host.SSHAuthenticator {
		v.retireSSHAuthenticator(previous.SSHAuthenticator)
	}
	if err := v.writeLocked(); err != nil {
		v.data = before
		if token != nil && host.Protocol == SSH {
			_ = deleteSSHAuthenticator(host.SSHAuthenticator)
		}
		return err
	}
	v.removeRetiredSSHAuthenticators()
	return nil
}

// DeleteHost removes one record and reports whether it existed.
func (v *Vault) DeleteHost(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	index := slices.IndexFunc(v.data.Hosts, func(h Host) bool { return h.ID == id })
	if index < 0 {
		return nil
	}
	before := v.data
	v.retireSSHAuthenticator(before.Hosts[index].SSHAuthenticator)
	v.data.Hosts = slices.Delete(slices.Clone(before.Hosts), index, index+1)
	if err := v.writeLocked(); err != nil {
		v.data = before
		return err
	}
	v.removeRetiredSSHAuthenticators()
	return nil
}

// writeLocked encrypts and atomically replaces the vault file. A temporary file
// keeps a crash mid-write from destroying the previous contents.
func (v *Vault) writeLocked() error {
	plain, err := json.Marshal(v.data)
	if err != nil {
		return err
	}
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	sealed := v.aead.Seal(nil, nonce, plain, header)
	payload := make([]byte, 0, len(header)+len(nonce)+len(sealed))
	payload = append(payload, header...)
	payload = append(payload, nonce...)
	payload = append(payload, sealed...)

	temp := v.path + ".tmp"
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = file.Write(payload); err != nil {
		file.Close()
		os.Remove(temp)
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		os.Remove(temp)
		return err
	}
	if err = file.Close(); err != nil {
		os.Remove(temp)
		return err
	}
	return os.Rename(temp, v.path)
}
