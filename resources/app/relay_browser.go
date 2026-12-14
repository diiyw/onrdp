package app

import (
	"context"
	"image"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/module"
	"onrdp/internal/i18n"
	"onrdp/internal/relay"
	"onrdp/internal/store"
)

type relayBrowser struct {
	address, key string
	connection   *relayConnection
	catalog      store.Data
	visible      bool
	err          error
	pending      <-chan relayCatalogResult
	cancel       context.CancelFunc
}

type relayConnection struct {
	peer   relay.Peer
	ctx    context.Context
	cancel context.CancelFunc
}

type relayHost struct {
	host store.Host
	id   string
	conn *relayConnection
}

type relayCatalogResult struct {
	conn    relay.Peer
	config  store.RelayPeer
	catalog relay.Catalog
	err     error
}

const relayHostPrefix = "relay/"

func (m *Mod) libraryBook() store.Data {
	if m.relayBrowser.visible {
		return m.relayBrowser.catalog
	}
	return m.vault.Snapshot()
}

func (m *Mod) findRelayHost(id string) *relayHost {
	b := &m.relayBrowser
	if b.connection == nil || !strings.HasPrefix(id, relayHostPrefix) {
		return nil
	}
	for _, host := range b.catalog.Hosts {
		if host.ID == id {
			return &relayHost{host: host, id: strings.TrimPrefix(id, relayHostPrefix), conn: b.connection}
		}
	}
	return nil
}

func (m *Mod) relayPage(c *module.Context) {
	b := &m.relayBrowser
	config := m.vault.Settings().RelayPeer
	if b.pending == nil {
		b.address, b.key = config.Address, config.Key
	}
	m.route("relay")
	if err := c.Content().SyncHTML(); err != nil {
		m.toast(err)
	}
	m.value(c, "relay-address", b.address)
	m.value(c, "relay-key", b.key)
	m.renderRelayBrowser()
}

func relayEndpoint(value string) (string, error) {
	address := strings.TrimSpace(value)
	port := strconv.Itoa(relay.DefaultPort)
	host := address
	if name, number, err := net.SplitHostPort(address); err == nil {
		host, port = name, number
	} else if ip, err := netip.ParseAddr(strings.Trim(address, "[]")); err == nil {
		host = ip.String()
	}
	number, err := strconv.Atoi(port)
	if host == "" || strings.ContainsAny(host, " /\\@\r\n\t\x00[]") || err != nil || number < 1 || number > 65535 {
		return "", i18n.NewError("请输入有效的中转地址")
	}
	if strings.Contains(host, ":") {
		if _, err := netip.ParseAddr(host); err != nil {
			return "", i18n.NewError("请输入有效的中转地址")
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(number)), nil
}

func (m *Mod) connectRelay() {
	b := &m.relayBrowser
	if b.pending != nil {
		return
	}
	address, err := relayEndpoint(b.address)
	if err != nil {
		b.err = err
		m.renderRelayBrowser()
		return
	}
	config := store.RelayPeer{Address: address, Key: strings.TrimSpace(b.key)}
	peer, err := relay.NewPeer(config.Address, config.Key)
	if err != nil {
		b.err = err
		m.renderRelayBrowser()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan relayCatalogResult, 1)
	b.pending, b.cancel, b.err = result, cancel, nil
	m.renderRelayBrowser()
	wake := m.library.target.wake
	go func() {
		catalog, err := peer.List(ctx)
		result <- relayCatalogResult{peer, config, catalog, err}
		wake()
	}()
}

func (m *Mod) syncRelayBrowser(c *module.Context) {
	b := &m.relayBrowser
	select {
	case result := <-b.pending:
		b.cancel()
		b.pending, b.cancel, b.err = nil, nil, result.err
		if result.err != nil {
			m.renderRelayBrowser()
			if m.page != "relay" {
				m.toast(result.err)
			}
			m.dirty = true
			return
		}
		settings := m.vault.Settings()
		if settings.RelayPeer != result.config {
			settings.RelayPeer = result.config
			m.toast(m.vault.SaveSettings(settings))
		}
		if b.connection == nil || b.connection.peer != result.conn {
			m.closeRelayConnection()
			ctx, cancel := context.WithCancel(context.Background())
			b.connection = &relayConnection{result.conn, ctx, cancel}
		}
		b.catalog = store.Data{Groups: result.catalog.Groups}
		for _, h := range result.catalog.Hosts {
			if h.ID == "" {
				continue
			}
			b.catalog.Hosts = append(b.catalog.Hosts, store.Host{
				ID: relayHostPrefix + h.ID, Name: h.Name, Protocol: h.Protocol, Address: h.Address, Group: h.Group,
				Port: h.Port, Width: h.Width, Height: h.Height, Clipboard: h.Clipboard,
			})
		}
		if m.page == "relay" {
			m.showRelayHosts(c, true)
		}
		m.renderRelayBrowser()
		m.listDirty, m.dirty = true, true
	default:
	}
}

func (m *Mod) showRelayHosts(c *module.Context, show bool) {
	if m.relayBrowser.visible != show {
		m.relayBrowser.visible = show
		m.selectLibraryHost("")
		m.query = ""
		m.collapsedSearchGroups = nil
		m.value(c, "search", "")
	}
	m.sidebarCollapsed = false
	m.route("hosts")
}

func (m *Mod) renderRelayBrowser() {
	b := &m.relayBrowser
	status := ""
	switch {
	case b.pending != nil:
		status = m.tr("正在连接…")
	case b.err != nil:
		status = i18n.ErrorText(m.language, b.err)
	case b.connection != nil:
		status = m.tr("已连接到 %s", b.connection.peer.Address)
	}
	m.text("relay-status", status)
	m.hide("relay-status", status == "")
	m.hide("relay-view", b.connection == nil)
	m.hide("relay-disconnect", b.connection == nil && b.pending == nil)
	if b.pending != nil {
		m.node("relay-connect").SetAttribute("disabled", "")
	} else {
		m.node("relay-connect").RemoveAttribute("disabled")
	}
}

func (m *Mod) closeRelayConnection() {
	b := &m.relayBrowser
	if b.connection == nil {
		return
	}
	b.connection.cancel()
	b.connection, b.catalog = nil, store.Data{}
	for _, tab := range slices.Clone(m.tabs) {
		if tab.relayHost != nil {
			m.closeTab(tab.selected)
		}
	}
}

func (m *Mod) disconnectRelay(c *module.Context) {
	b := &m.relayBrowser
	if b.cancel != nil {
		b.cancel()
		b.pending, b.cancel = nil, nil
	}
	b.err = nil
	wasVisible := b.visible
	m.closeRelayConnection()
	if wasVisible {
		m.showRelayHosts(c, false)
	}
	m.renderRelayBrowser()
	m.dirty = true
}

func (m *Mod) startRelaySession(h *relayHost) {
	prompt := &jumpKeyPrompt{wake: m.target.wake}
	m.jumpPrompt = prompt
	m.releaseDesktopInput()
	if h.host.Protocol == store.SSH {
		m.startSSHTerminal(h.host, func(ctx context.Context, s *sshTerminal, _ image.Point, input <-chan []byte) error {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(h.conn.ctx, cancel)
			defer stop()
			return runRelaySSH(ctx, h.conn, h.id, s, input, prompt)
		})
	} else {
		if m.client != nil {
			m.client.Close()
		}
		client := openRelayDesktop(h.conn.ctx, h.conn.peer, h.id, m.target.wake, prompt)
		m.client = client
		if h.host.Protocol == store.Android {
			m.relayTabs = nil
			m.androidTap = image.Rectangle{}
			m.listDirty = true
			m.renderToolbar()
			client.send(relay.Input{Kind: "android-tabs"})
		}
		m.showConnecting(0, 0)
	}
}
