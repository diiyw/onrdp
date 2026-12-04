package app

import (
	"crypto/rand"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/module"
	"onrdp/internal/i18n"
	"onrdp/internal/mcpserver"
	"onrdp/internal/store"
	"onrdp/internal/update"
)

type mcpSettings struct {
	server    *mcpserver.Server
	app       *mcpApp
	err       error
	ip, port  string
	enabled   bool
	showToken bool
}

func mcpDefaults(config store.MCPSettings) store.MCPSettings {
	if config.IP == "" {
		config.IP = "127.0.0.1"
	}
	if config.Port == 0 {
		config.Port = 8765
	}
	return config
}

func mcpAddress(config store.MCPSettings) string {
	return net.JoinHostPort(config.IP, strconv.Itoa(config.Port))
}

func (m *Mod) mountMCP() {
	m.mcp.app = &mcpApp{mod: m, vault: m.vault, wake: m.library.target.wake, queue: make(chan func(*module.Context), 8)}
	settings := m.vault.Settings()
	if settings.MCP.Enabled {
		m.mcp.err = m.configureMCP(settings, false)
	}
}

func (m *Mod) resetMCPForm(c *module.Context) {
	config := mcpDefaults(m.vault.Settings().MCP)
	m.mcp.ip, m.mcp.port = config.IP, strconv.Itoa(config.Port)
	m.mcp.enabled = config.Enabled
	m.value(c, "setting-mcp-ip", m.mcp.ip)
	m.value(c, "setting-mcp-port", m.mcp.port)
	m.value(c, "setting-mcp-token", config.Token)
	m.mcp.showToken = false
}

func (m *Mod) renderMCPSettings(config store.MCPSettings) {
	m.toggle("setting-mcp-enabled", m.mcp.enabled)
	status := m.tr("MCP 已关闭")
	if m.mcp.server != nil {
		endpoint := url.URL{Scheme: "http", Host: mcpAddress(mcpDefaults(config)), Path: mcpserver.Path}
		status = m.tr("MCP 地址 %s", endpoint.String())
	} else if m.mcp.err != nil {
		status = i18n.ErrorText(m.language, m.mcp.err)
	}
	m.text("setting-mcp-status", status)
	m.hide("setting-mcp-token-toggle", m.mcp.server == nil)
	m.hide("setting-mcp-token-row", m.mcp.server == nil || !m.mcp.showToken)
	m.node("setting-mcp-token-toggle").SetAttribute("aria-expanded", strconv.FormatBool(m.mcp.showToken))
	m.hide("setting-mcp-copy", m.host == nil || m.host.SetClipboardText == nil)
}

func (m *Mod) saveMCP(c *module.Context) {
	ip, err := netip.ParseAddr(strings.TrimSpace(m.mcp.ip))
	if err != nil {
		m.toast(i18n.NewError("请输入有效的监听 IP 地址"))
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(m.mcp.port))
	if err != nil || port < 1 || port > 65535 {
		m.toast(i18n.NewError("端口必须介于 1 和 65535 之间"))
		return
	}

	settings := m.vault.Settings()
	settings.MCP.IP = ip.String()
	settings.MCP.Port = port
	settings.MCP.Enabled = m.mcp.enabled
	if err := m.configureMCP(settings, true); err != nil {
		m.toast(err)
		m.renderMCPSettings(m.vault.Settings().MCP)
		m.dirty = true
		return
	}
	m.mcp.err = nil
	m.resetMCPForm(c)
	m.renderMCPSettings(m.vault.Settings().MCP)
	m.showToast(m.tr("MCP 设置已保存"))
	m.dirty = true
}

func (m *Mod) configureMCP(settings store.Settings, save bool) error {
	config := mcpDefaults(settings.MCP)
	if config.Enabled && config.Token == "" {
		config.Token = rand.Text()
		save = true
	}
	settings.MCP = config
	previous := mcpDefaults(m.vault.Settings().MCP)
	running := m.mcp.server != nil
	replace := running && (!config.Enabled || previous != config)
	if replace {
		m.closeMCP()
	}
	var listener net.Listener
	if config.Enabled && m.mcp.server == nil {
		var err error
		listener, err = listenMCP(config)
		if err != nil {
			if replace {
				m.restoreMCP(previous)
			}
			return err
		}
	}
	if save {
		if err := m.vault.SaveSettings(settings); err != nil {
			if listener != nil {
				_ = listener.Close()
			}
			if replace {
				m.restoreMCP(previous)
			}
			return err
		}
	}
	if listener != nil {
		m.mcp.server = mcpserver.Serve(listener, update.CurrentVersion(), config.Token, m.mcp.app)
	}
	return nil
}

func listenMCP(config store.MCPSettings) (net.Listener, error) {
	listener, err := net.Listen("tcp", mcpAddress(config))
	if err != nil {
		return nil, i18n.NewError("MCP 监听失败（%s）", err.Error())
	}
	return listener, nil
}

func (m *Mod) restoreMCP(config store.MCPSettings) {
	listener, err := listenMCP(config)
	m.mcp.err = err
	if err == nil {
		m.mcp.server = mcpserver.Serve(listener, update.CurrentVersion(), config.Token, m.mcp.app)
	}
}

func (m *Mod) closeMCP() {
	if m.mcp.server != nil {
		m.mcp.server.Close()
		m.mcp.server = nil
	}
}

func (m *Mod) copyMCPToken() {
	if m.mcp.server == nil || m.host == nil || m.host.SetClipboardText == nil {
		return
	}
	m.host.SetClipboardText(m.vault.Settings().MCP.Token, func(ok bool) {
		if ok {
			m.showToast(m.tr("已复制 MCP 访问令牌"))
		}
	})
}
