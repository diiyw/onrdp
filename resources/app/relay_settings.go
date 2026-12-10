package app

import (
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/module"
	"onrdp/internal/i18n"
	"onrdp/internal/relay"
	"onrdp/internal/store"
)

type relaySettings struct {
	server        *relay.Server
	err           error
	ip, port, key string
	showKey       bool
}

func relayDefaults(config store.RelaySettings) store.RelaySettings {
	if config.IP == "" {
		config.IP = "0.0.0.0"
	}
	if config.Port == 0 {
		config.Port = relay.DefaultPort
	}
	return config
}

func (m *Mod) mountRelay() {
	settings := m.vault.Settings()
	if settings.Relay.Enabled {
		m.relaySettings.err = m.startRelay(settings, settings.Relay)
	}
}

func (m *Mod) startRelay(settings store.Settings, config store.RelaySettings) error {
	config = relayDefaults(config)
	if config.Secret == "" {
		config.Secret = relay.NewSecret()
	}
	id, err := relay.IdentityFromSecret(config.Secret)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(config.IP, strconv.Itoa(config.Port))
	server, err := relay.Listen(address, id, relayService(m.vault, m.sshHostKeyDir, m.window != nil))
	if err != nil {
		return i18n.NewError("中转服务监听失败（%s）", err.Error())
	}
	config.Enabled = true
	if settings.Relay != config {
		settings.Relay = config
		if err := m.vault.SaveSettings(settings); err != nil {
			server.Close()
			return err
		}
	}
	m.relaySettings.server = server
	m.relaySettings.key = id.Key()
	return nil
}

func (m *Mod) closeRelay() {
	if server := m.relaySettings.server; server != nil {
		server.Close()
		m.relaySettings.server = nil
	}
	m.relaySettings.key = ""
}

func (m *Mod) resetRelaySettings(c *module.Context) {
	config := relayDefaults(m.vault.Settings().Relay)
	m.relaySettings.ip, m.relaySettings.port = config.IP, strconv.Itoa(config.Port)
	m.value(c, "setting-relay-ip", m.relaySettings.ip)
	m.value(c, "setting-relay-port", m.relaySettings.port)
	m.relaySettings.showKey = false
	m.value(c, "setting-relay-key", "")
}

func (m *Mod) renderRelaySettings() {
	r := &m.relaySettings
	status, action := m.tr("中转服务已停止"), m.tr("启动中转服务")
	if r.server != nil {
		config := relayDefaults(m.vault.Settings().Relay)
		status = m.tr("正在监听 %s", net.JoinHostPort(config.IP, strconv.Itoa(config.Port))+"/UDP")
		action = m.tr("停止中转服务")
	} else if r.err != nil {
		status = i18n.ErrorText(m.language, r.err)
	}
	for _, id := range []string{"setting-relay-ip", "setting-relay-port"} {
		if r.server == nil {
			m.node(id).RemoveAttribute("readonly")
		} else {
			m.node(id).SetAttribute("readonly", "")
		}
	}
	m.text("setting-relay-status", status)
	m.text("setting-relay-action", action)
	m.hide("setting-relay-show-key", r.server == nil)
	m.hide("setting-relay-key-row", r.server == nil || !r.showKey)
	m.hide("setting-relay-copy", m.host == nil || m.host.SetClipboardText == nil)
	m.node("setting-relay-show-key").SetAttribute("aria-expanded", strconv.FormatBool(r.showKey))
}

func (m *Mod) toggleRelay(c *module.Context) {
	settings := m.vault.Settings()
	r := &m.relaySettings
	if r.server != nil {
		settings.Relay.Enabled = false
		if err := m.vault.SaveSettings(settings); err != nil {
			m.toast(err)
			return
		}
		m.closeRelay()
	} else {
		ip, err := netip.ParseAddr(strings.TrimSpace(r.ip))
		if err != nil {
			m.toast(i18n.NewError("请输入有效的监听 IP 地址"))
			return
		}
		port, err := strconv.Atoi(strings.TrimSpace(r.port))
		if err != nil || port < 1 || port > 65535 {
			m.toast(store.ErrPortRange)
			return
		}
		config := settings.Relay
		config.IP, config.Port = ip.String(), port
		if err := m.startRelay(settings, config); err != nil {
			r.err = err
			m.renderRelaySettings()
			return
		}
	}
	r.err = nil
	m.resetRelaySettings(c)
	m.renderRelaySettings()
}
