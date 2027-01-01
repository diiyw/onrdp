package app

import (
	"fmt"
	"image"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	"github.com/onix-engine/onix/ui"
	htmlui "github.com/onix-engine/onix/ui/html"
	"onrdp/internal/audio"
	"onrdp/internal/authenticator"
	"onrdp/internal/i18n"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/remotefs"
	"onrdp/internal/rustdesk"
	"onrdp/internal/rustdesk/winsession"
	"onrdp/internal/scrcpy"
	"onrdp/internal/store"
	"onrdp/internal/update"
)

type connectionTab struct {
	sound              *audio.Control
	rates              desktopRates
	files              *fileSession
	jumpPrompt         *jumpKeyPrompt
	detached           *fullscreenSession
	target             renderTarget
	badgeColor         string
	preview            string
	client             remoteClient
	frame              *frameTexture
	selected           string
	statusLine         string
	status             rdpclient.Snapshot
	sessionQuality     rdpclient.Quality
	toolbar            tabToolbar
	mirror             *androidMirror
	androidTap         image.Rectangle
	androidComposing   bool
	ssh                *sshTerminal
	reconnectRequested bool
	relayHost          *relayHost
	relayTabs          *androidTabList
}

// Mod owns the address book and the shared window displaying the active tab.
type Mod struct {
	*connectionTab
	library               connectionTab
	tabs                  []*connectionTab
	resumeTab             *connectionTab
	libraryHost           string
	libraryAddress        string
	libraryStates         map[string]rdpclient.State
	libraryGroup          string
	picker                *hostPicker
	popupTap              popupTap
	hostGroupPickerOpen   bool
	sidebarCollapsed      bool
	sidebarAddOpen        bool
	groupRows             map[string]module.HTMLNode
	groupEdit             *groupEditor
	hostDrag              hostDrag
	images                *htmlui.Images
	toastMessage          string
	toastUntil            time.Time
	fields                map[string]string
	pendingHostFields     map[string]struct{}
	nodes                 map[string]module.HTMLNode
	vault                 *store.Vault
	root                  module.HTMLNode
	host                  *module.Host
	confirm               string
	shownJumpKey          *jumpKeyRequest
	shownWindowsSessions  *winsession.Prompt
	jumpEnabled           bool
	language              string
	query                 string
	page                  string
	draft                 store.Host
	listDirty             bool
	revealTab             bool
	lastRowClick          rowClick
	remoteX               int
	remoteY               int
	elapsed               float32
	expandedGroups        map[string]bool
	collapsedSearchGroups map[string]bool
	pressed               [3]bool
	heldKeys              []rdpclient.Key
	dirty                 bool
	focusInput            bool
	focusHostName         bool
	fullscreen            bool
	floatingToolbar       floatingToolbar
	window                *platform.DesktopWindow
	android               androidPicker
	sshHostKeyDir         string
	sshCopyMenu           bool
	remoteFileMenu        bool
	sshCredentialPicker   string
	sshAuthenticatorDraft *authenticator.Token
	sshAuthenticatorReuse sshAuthenticatorSource
	sshAuthDialog         *sshAuthDialog
	fileDialog            *remoteFileEdit
	fileRename            *remoteFileEdit
	fileRows              remoteFileRows
	updates               appUpdate
	sshOTPPromptsDraft    string
	sshScrollbackDraft    string
	mcp                   mcpSettings
	relaySettings         relaySettings
	relayBrowser          relayBrowser
}

type rowClick struct {
	id   string
	at   time.Time
	x, y float32
}

func (m *Mod) node(id string) module.HTMLNode {
	if n, ok := m.nodes[id]; ok {
		return n
	}
	n, _ := m.root.FindByID(id)
	m.nodes[id] = n
	return n
}

func (m *Mod) text(id, value string)       { m.node(id).SetText(value) }
func (m *Mod) hide(id string, hidden bool) { m.node(id).SetHidden(hidden) }
func (m *Mod) class(id, value string)      { m.node(id).SetAttribute("class", value) }

func (m *Mod) value(c *module.Context, id, value string) {
	m.node(id).SetAttribute("value", value)
	if control, ok := c.Content().HTMLControl(c.Content().Root(), id); ok {
		c.Content().SetControlValue(control, value)
	}
}

// Install wires the HTML page to the vault. A failure to open storage keeps the
// app usable and shows the fatal panel instead of crashing.
func (m *Mod) Install(c *module.Context) error {
	var err error
	m.root, err = module.HTML(c, c.Root())
	if err != nil {
		return err
	}
	m.connectionTab = &m.library
	m.host = c.Host()
	m.window = platform.MountingWindow(m.host)
	session := pendingFullscreen[m.window]
	delete(pendingFullscreen, m.window)
	m.nodes = make(map[string]module.HTMLNode)
	m.expandedGroups = make(map[string]bool)

	if m.host != nil {
		m.hide("rdp-fullscreen", m.host.ToggleFullscreen == nil)
		if m.window != nil {
			m.configureWindowControls(runtime.GOOS)
		}
		if m.host.SetWindowDragRegion != nil {
			m.host.SetWindowDragRegion(m.titleDragRegion)
		}
	}
	m.fields = make(map[string]string)
	m.language = i18n.Resolve("", platform.SystemLocale())
	m.localize()

	if session != nil {
		m.vault = session.owner.vault
		m.sshHostKeyDir = session.owner.sshHostKeyDir
	} else {
		dir, key, keyErr := platform.Storage()
		if keyErr != nil {
			m.showFatal(keyErr)
			return nil
		}
		m.sshHostKeyDir = filepath.Join(dir, "ssh-host-keys")
		m.vault, err = store.Open(dir, key)
		clear(key)
		if err != nil {
			m.showFatal(err)
			return nil
		}
	}
	m.localize()
	m.applyTheme(m.vault.Settings().DarkTheme)
	m.page = "hosts"
	m.dirty = true
	m.frame = &frameTexture{}
	if surface, ok := c.Content().Get[htmlui.Surface](c.Content().Root()); ok && surface.Images != nil {
		// Reuse the project provider for every non-framebuffer source so the
		// bundled icons keep resolving through the scoped mod filesystem.
		m.images = surface.Images
		if previous, installed := surface.Images.Provider.(*frameTexture); installed {
			m.frame = previous
		} else {
			m.frame.previous = surface.Images.Provider
			surface.Images.Provider = m.frame
		}
	}
	if m.window != nil {
		if err := c.Content().Insert(c.Content().Root(), platform.TextInputCaret{ControlID: "rdp-input", Bounds: m.sessionCaretRect}); err != nil {
			return err
		}
		m.bindDesktopInput()
		m.window.FullscreenAction = func() bool {
			if m.window.IsSession() {
				m.releaseMouseCapture()
				m.window.Close()
				return true
			}
			return m.window.OpenFullscreen != nil && m.detachTab()
		}
	} else {
		platform.Register(platform.Hooks{
			Language: func() string { return m.vault.Settings().Language },
			Active:   func() int { return len(m.tabs) },
			Resume:   func() {}, Close: func() {
				for _, tab := range m.tabs {
					if tab.client != nil {
						tab.client.Close()
					}
				}
			},
		})
	}
	m.library.target.bind(m.host)
	if session != nil {
		tab := session.tab
		tab.target.bind(m.host)
		m.activateTab(tab)
		m.setFullscreen(true)
		m.node("shell").SetAttribute("data-session-window", "true")
		toolbar := m.node("rdp-toolbar")
		toolbar.Remove()
		m.node("shell").Append(toolbar)
		m.hide("titlebar", true)
		m.revealTab = false
		if h, ok := m.sessionHost(); ok && m.host.SetWindowTitle != nil {
			m.host.SetWindowTitle(h.Name + " · OnRDP")
		}
		return nil
	}
	if m.window != nil && m.host != nil && m.host.RequestRender != nil {
		m.updates.client = update.New()
	}
	m.mountMCP()
	m.mountRelay()
	m.route("hosts")
	m.settings()
	m.renderLists()
	return nil
}

func (m *Mod) showFatal(err error) {
	m.hide("fatal", false)
	m.text("fatal-message", i18n.ErrorText(m.language, err))
}

func (m *Mod) Update(c *module.Context, tick module.Tick) error {
	if m.vault == nil {
		return nil
	}
	if tab := m.resumeTab; tab != nil {
		m.resumeTab = nil
		if slices.Contains(m.tabs, tab) && tab.detached == nil {
			m.activateTab(tab)
		}
	}
	m.syncAndroidDevices()
	m.syncRelayBrowser(c)
	m.syncUpdates(time.Now())
	if m.revealTab {
		m.revealActiveTab(c)
	}
	if m.page == "edit" {
		m.syncHostFields(c)
	}
	if m.page == "edit" && m.focusHostName {
		if field, ok := c.Content().HTMLControl(c.Content().Root(), "field-name"); ok {
			m.focusHostName = !c.Content().Focus(field)
		}
	}
	if m.picker != nil {
		if state, ok := c.Content().Resource[*input.State](); ok && state.KeyPressed(input.KeyEscape) {
			m.closeHostPicker()
		}
	} else if m.page != "rdp" {
		m.launcherKeys(c)
	}
	host := c.Host()
	if m.page == "rdp" {
		if m.remoteFileMenu {
			if state, ok := c.Content().Resource[*input.State](); ok && state.KeyPressed(input.KeyEscape) {
				m.closeRemoteFileMenu()
			}
		}
		if m.reconnectRequested && m.confirm == "" {
			m.reconnectRequested = false
			m.retryConnection()
		}
		if err := m.focusSessionInput(c); err != nil {
			return err
		}
	}
	// Remote pixels must reach the screen on the frame they arrive, so the
	// throttle below deliberately does not gate the session flush: a dropped
	// flush would leave the app idle with a stale picture.
	if m.page == "rdp" {
		if m.floatingToolbar.positioned || m.androidTabs() != nil {
			m.layoutToolbar()
		}
		if !m.isAndroid() {
			m.syncResolution()
		}
		m.updateSessionFrame(c)
		m.updateDesktopRates(time.Now())
		if m.status.State == rdpclient.StateClosed && m.mirror == nil {
			m.closeFiles()
		}
		if m.drainFiles() {
			m.dirty = true
		}
	}
	m.syncJumpPrompt()
	m.syncWindowsSessions(c)
	m.syncSSHAuthDialog(c)
	m.syncRemoteFileDialog(c)
	m.syncRemoteFileRename(c)
	m.syncFilePath(c)
	for _, tab := range m.tabs {
		if tab == m.connectionTab || tab.detached != nil {
			continue
		}
		tab.drainFiles()
		if tab.mirror != nil && tab.mirror.starting {
			tab.startPendingMirror(m.vault.Settings().Clipboard, tab.target.wake)
		}
		if tab.ssh != nil {
			tab.ssh.syncScrollbackLimit(m.vault.Settings().SSHScrollbackLines)
			tab.drainSSH()
		}
	}
	if m.mcp.app != nil {
		for range len(m.mcp.app.queue) {
			(<-m.mcp.app.queue)(c)
		}
	}

	m.elapsed += tick.Delta
	if m.elapsed >= .08 {
		m.elapsed = 0
		if m.page == "hosts" && !m.listDirty && m.groupEdit == nil && m.hostDrag.id == "" {
			for _, tab := range m.tabs {
				if tab.detached == nil && m.libraryStates[tab.selected] != tab.sessionStatus().State {
					m.listDirty, m.dirty = true, true
					break
				}
			}
		}
		if preference := i18n.Resolve(m.vault.Settings().Language, platform.SystemLocale()); preference != m.language {
			m.localize()
			m.settings()
		}
		if !m.toastUntil.IsZero() && time.Now().After(m.toastUntil) {
			m.toastMessage = ""
			m.toastUntil = time.Time{}
			m.renderToast()
			m.dirty = true
		}
	}
	if m.dirty {
		m.dirty = false
		if m.listDirty && !m.window.IsSession() {
			m.renderLists()
		}
		if m.page == "rdp" {
			m.renderSession()
		}
		if host != nil && host.RequestRender != nil {
			host.RequestRender()
		}
	}
	m.focusGroupEditor(c)
	return m.syncToolbarTooltip(c)
}

// syncSession mirrors the connection status into the page and adopts remote
// clipboard text, which must happen on the loop thread.
func (m *Mod) syncSession(c *module.Context) {
	if m.client == nil {
		return
	}
	if text, ok := m.client.TakeClipboard(); ok {
		if m.clipboardShared() && c.Host() != nil && c.Host().SetClipboardText != nil {
			c.Host().SetClipboardText(text, nil)
		}
		m.dirty = true
	}
	status := m.client.Status()
	if client, ok := m.client.(*relayDesktop); ok && m.isAndroid() {
		tabs := client.androidTabs()
		if status.State == rdpclient.StateClosed {
			tabs = nil
		}
		if tabs != m.relayTabs {
			m.relayTabs = tabs
			if tabs != nil {
				m.renderDisplays()
			}
			m.listDirty, m.dirty, m.revealTab = true, true, true
		}
	}
	if status.AudioAvailable != m.status.AudioAvailable || status.Width != m.status.Width || status.Height != m.status.Height || status.Decoder != m.status.Decoder || status.Codec != m.status.Codec {
		m.dirty = true
	}
	m.status = status
	line := m.statusText(status)
	if line != m.statusLine {
		m.statusLine = line
		m.dirty = true
	}
}

// clipboardShared reports whether the session needs clipboard forwarding by the app.
// RustDesk syncs the system clipboard through its native core.
func (m *Mod) clipboardShared() bool {
	if m.client == nil || !m.vault.Settings().Clipboard {
		return false
	}
	h, ok := m.sessionHost()
	return ok && h.Protocol != store.RustDesk && h.Clipboard
}

// pushClipboard publishes the local clipboard so a paste inside the remote
// session is served from it instead of an empty remote clipboard.
func (m *Mod) pushClipboard() {
	if !m.clipboardShared() || m.host == nil || m.host.Context == nil {
		return
	}
	if text, ok := m.host.Context.ClipboardText(); ok && text != "" {
		m.client.SetClipboard(text)
	}
}

func (m *Mod) statusText(status rdpclient.Snapshot) string {
	switch status.State {
	case rdpclient.StateConnecting:
		return m.tr("正在连接…")
	case rdpclient.StateConnected:
		return m.tr("已连接")
	default:
		if status.Error != nil {
			return m.tr("已断开")
		}
		return m.tr("未连接")
	}
}

func (m *Mod) route(page string) {
	m.closeHostPicker()
	m.setHostGroupPicker(false)
	m.setSSHCredentialPicker("")
	m.setSidebarAddMenu(false)
	m.cancelGroupEdit()
	m.cancelHostDrag()
	m.lastRowClick = rowClick{}
	m.hideToolbarTooltip()
	if m.page == "rdp" && page != "rdp" {
		m.releaseDesktopInput()
	}
	if page != "rdp" && m.connectionTab != &m.library {
		m.useTab(&m.library)
	}
	m.page = page
	if page == "settings" {
		m.showPreferences("connection")
	}
	m.focusHostName = page == "edit"
	m.focusInput = page == "rdp"
	for _, p := range []string{"hosts", "settings", "relay", "edit", "rdp"} {
		m.hide(p+"-page", p != page)
	}
	m.layoutSidebar()
	if page == "hosts" && !m.relayBrowser.visible {
		m.node("nav-home").SetAttribute("aria-current", "page")
	} else {
		m.node("nav-home").RemoveAttribute("aria-current")
	}
	selectSource(m.node("nav-settings"), page == "settings")
	selectSource(m.node("nav-relay"), page == "relay" || (page == "hosts" && m.relayBrowser.visible))
	m.hide("rdp-toolbar", page != "rdp")
	m.updateInputControl()
	m.renderToolbar()
	m.listDirty = true
	m.dirty = true
}

func selectSource(node module.HTMLNode, selected bool) {
	class, current := "nav-item", "false"
	if selected {
		class, current = "nav-item selected", "page"
	}
	node.SetAttribute("class", class)
	node.SetAttribute("aria-current", current)
}

func (m *Mod) toast(err error) {
	if err == nil {
		return
	}
	m.showToast(i18n.ErrorText(m.language, err))
}

func (m *Mod) showToast(message string) {
	m.toastMessage = message
	m.toastUntil = time.Now().Add(4 * time.Second)
	m.renderToast()
}

func (m *Mod) renderToast() {
	message := m.toastMessage
	if m.mirror != nil && m.mirror.apkNames != "" {
		progress := m.tr("正在安装 %s…", m.mirror.apkNames)
		if message != "" {
			progress += "\n" + message
		}
		message = progress
	}
	m.text("toast", message)
	m.hide("toast", message == "")
}

func (m *Mod) findHost(id string) (store.Host, bool) {
	for _, h := range m.vault.Snapshot().Hosts {
		if h.ID == id {
			return h, true
		}
	}
	return store.Host{}, false
}

func (m *Mod) sessionHost() (store.Host, bool) {
	if m.relayHost != nil {
		return m.relayHost.host, true
	}
	return m.findHost(m.selected)
}

func setNode(root module.HTMLNode, id, text string) {
	if n, ok := root.FindByID(id); ok {
		n.SetText(text)
	}
}

func setID(root module.HTMLNode, id, next string) {
	if n, ok := root.FindByID(id); ok {
		n.SetAttribute("id", next)
	}
}

func (m *Mod) connect(h store.Host) {
	if h.Protocol == store.SSH {
		m.connectSSH(h)
		return
	}
	if m.client == nil {
		return
	}
	m.releaseDesktopInput()
	cfg := desktopConfig(h, m.vault.Settings())
	cfg.Dial = m.localJumpDialer(h)
	cfg.Audio.Control = m.sound
	m.sessionQuality = cfg.Quality
	m.client.Connect(cfg)
	if provider, ok := m.client.(interface{ Files() remotefs.FileRunner }); ok {
		m.openFiles(provider.Files())
	}
	m.showConnecting(cfg.Width, cfg.Height)
}

func desktopConfig(h store.Host, settings store.Settings) rdpclient.Config {
	width, height := h.Resolution()
	quality := rdpclient.Quality(h.Quality).Normalized()
	width, height = quality.Resolution(width, height)
	cfg := rdpclient.Config{
		Host:          h.Address,
		Port:          h.Port,
		Username:      h.User,
		Password:      h.Password,
		Domain:        h.Domain,
		Width:         width,
		Height:        height,
		Quality:       quality,
		Clipboard:     settings.Clipboard && (h.Protocol == store.RustDesk || h.Clipboard),
		Reconnect:     settings.Reconnect,
		Console:       h.ConsoleMode,
		RDPBitmapOnly: h.RDPBitmapOnly,
		RDPEffects:    rdpclient.DesktopEffects(h.RDPEffects),
	}
	if h.Protocol == store.VNC {
		cfg.Protocol = rdpclient.ProtocolVNC
		cfg.VNCPreferRaw, cfg.VNCUpdateRate = h.VNCPreferRaw, h.VNCUpdateRate
		cfg.Width, cfg.Height = 0, 0
	}
	return cfg
}

func (m *Mod) showConnecting(width, height int) {
	m.statusLine = m.tr("正在连接…")
	m.status = rdpclient.Snapshot{State: rdpclient.StateConnecting, Width: width, Height: height}
	m.hide("rdp-error", true)
	m.hide("rdp-overlay", false)
	m.text("rdp-overlay-text", m.tr("正在连接…"))
	m.hide("rdp-overlay-retry", true)
}

func (m *Mod) updateSessionFrame(c *module.Context) {
	if m.ssh != nil {
		m.updateSSH()
		return
	}
	if m.mirror != nil {
		m.syncMirror()
		return
	}
	m.syncSession(c)
	m.flushFrame()
}

// flushFrame publishes pending remote pixels into the page texture. The upload
// must run on the loop thread, and re-pointing the image source is only needed
// when the texture object itself was replaced.
func (m *Mod) flushFrame() {
	if m.client == nil || m.frame == nil {
		return
	}
	var regions []rdpclient.Region
	var width, height int
	var generation uint64
	if desktop, ok := m.client.(bufferedDesktop); ok {
		regions, width, height, generation = desktop.FlushInto(&m.frame.display)
		// The client's reusable region list must not pin the display after
		// the tab is hidden.
		defer clear(regions)
	} else {
		regions, width, height, generation = m.client.Flush()
	}
	if width <= 0 || height <= 0 {
		return
	}
	m.applySessionFrame(regions, width, height, generation)
	if len(regions) > 0 {
		m.dirty = true
	}
}

func (m *Mod) applySessionFrame(regions []rdpclient.Region, width, height int, generation uint64) {
	if len(regions) > 0 {
		m.rates.frames++
	}
	if m.frame.Apply(regions, width, height, generation) {
		m.androidTap = image.Rectangle{}
		m.node("rdp-frame").SetAttribute("src", m.frame.Source())
	}
}

func (m *Mod) edit(c *module.Context, id string) {
	if strings.HasPrefix(id, relayHostPrefix) {
		return
	}
	if m.relayBrowser.visible {
		m.showRelayHosts(c, false)
	}
	h := store.Host{Port: 3389, Width: 1600, Height: 900, Clipboard: true}
	if id != "" {
		var ok bool
		h, ok = m.findHost(id)
		if !ok {
			return
		}
	} else if selected, ok := m.findHost(m.libraryHost); ok {
		h.Group = selected.Group
	}
	m.openHostEditor(c, h, false)
}

func (m *Mod) openHostEditor(c *module.Context, h store.Host, duplicate bool) {
	m.clearSSHAuthenticatorDraft(c)
	existing := h.ID != ""
	title := "添加主机"
	if duplicate {
		title = "复制主机"
		if h.SSHAuthenticator != "" {
			m.sshAuthenticatorReuse = sshAuthenticatorSource{ref: h.SSHAuthenticator, label: sshHostLabel(h)}
			h.SSHAuthenticator = ""
		}
		h.Name = m.tr("%s - 副本", h.Name)
	} else if existing {
		title = "编辑主机"
	}
	if !existing || duplicate {
		h.ID = store.NewID()
	}
	m.draft = h
	m.hide("host-protocol", existing)
	m.hide("protocol-rustdesk", m.window == nil || !rustDeskSupported)
	m.hide("protocol-android", m.window == nil)
	m.hide("protocol-ssh", m.window == nil)
	quality := h.RustDeskQuality.Normalized()
	m.fields = map[string]string{
		"name": h.Name, "adb": "", "rustdesk-id": "", "rustdesk-password": "", "address": h.Address, "port": strconv.Itoa(h.Port),
		"user": h.User, "domain": h.Domain, "group": h.Group, "password": h.Password,
		"ssh-port": "22", "ssh-user": "", "ssh-key": "", "ssh-password": "", "ssh-passphrase": "", "ssh-authenticator": "",
		"vnc-port": "5900", "vnc-password": "", "vnc-update-rate": "",
		"android-bitrate": "", "android-fps": "",
		"width": strconv.Itoa(h.Width), "height": strconv.Itoa(h.Height),
		"rustdesk-id-server": h.RustDeskNetwork.IDServer, "rustdesk-relay-server": h.RustDeskNetwork.RelayServer,
		"rustdesk-key":           h.RustDeskNetwork.Key,
		"rustdesk-image-quality": strconv.Itoa(quality.ImageQuality), "rustdesk-fps": strconv.Itoa(quality.FPS),
	}
	m.jumpEnabled = h.SSHJump != (store.SSHJump{})
	maps.Copy(m.fields, jumpEditorFields(h.SSHJump))
	switch h.Protocol {
	case store.SSH:
		m.fields["ssh-port"] = strconv.Itoa(h.Port)
		m.fields["ssh-key"], m.fields["ssh-user"] = h.SSHKeyPath, h.User
		if h.SSHKeyPath == "" {
			m.fields["ssh-password"] = h.Password
		} else {
			m.fields["ssh-passphrase"] = h.Password
		}
		m.fields["password"], m.fields["user"] = "", ""
	case store.VNC:
		m.fields["vnc-port"] = strconv.Itoa(h.Port)
		m.fields["vnc-password"] = h.Password
		if h.VNCUpdateRate > 0 {
			m.fields["vnc-update-rate"] = strconv.Itoa(h.VNCUpdateRate)
		}
		m.fields["password"] = ""
	case store.RustDesk:
		m.fields["rustdesk-id"] = h.Address
		m.fields["rustdesk-password"] = h.Password
		m.fields["password"] = ""
	case store.Android:
		m.fields["adb"] = h.Address
		if h.AndroidVideo.BitRateKbps != 0 {
			m.fields["android-bitrate"] = strconv.FormatUint(uint64(h.AndroidVideo.BitRateKbps), 10)
		}
		if h.AndroidVideo.MaxFPS != 0 {
			m.fields["android-fps"] = strconv.FormatUint(uint64(h.AndroidVideo.MaxFPS), 10)
		}
	}
	m.pendingHostFields = make(map[string]struct{}, len(m.fields))
	for name, value := range m.fields {
		m.node("field-"+name).SetAttribute("value", value)
		m.pendingHostFields[name] = struct{}{}
	}
	m.text("edit-title", m.tr(title))
	m.hide("edit-delete", !existing || duplicate)
	m.toggle("field-clipboard", h.Clipboard)
	m.toggle("field-console", h.ConsoleMode)
	m.toggle("rustdesk-force-relay", h.RustDeskNetwork.ForceRelay)
	m.route("edit")
	m.renderHostProtocol()
	if h.Protocol == store.Android {
		m.refreshAndroidDevices()
	}
	if err := c.Content().SyncHTML(); err != nil {
		m.toast(err)
	}
	m.syncHostFields(c)
	m.goToSection(c, "basic")
}

// Onix retains edits to hidden controls. Load each live value once its control exists.
func (m *Mod) syncHostFields(c *module.Context) {
	content := c.Content()
	for name := range m.pendingHostFields {
		if control, ok := content.HTMLControl(content.Root(), "field-"+name); ok && content.SetControlValue(control, m.fields[name]) {
			delete(m.pendingHostFields, name)
		}
	}
}

func (m *Mod) renderHostProtocol() {
	android := m.draft.Protocol == store.Android
	rustDesk := m.draft.Protocol == store.RustDesk
	vnc := m.draft.Protocol == store.VNC
	ssh := m.draft.Protocol == store.SSH
	rdp := !android && !rustDesk && !vnc && !ssh
	if !ssh {
		m.setSSHCredentialPicker("")
	}
	m.text("editor-protocol", protocolName(m.draft))
	m.choice("protocol-ssh", ssh)
	m.hide("ssh-port", !ssh)
	m.hide("ssh-credentials", !ssh)
	m.hide("ssh-authenticator", !ssh)
	m.hide("editor-credentials", android)
	m.hide("section:credentials", android)
	m.hide("section:devices", !android)
	m.hide("section:video", !android)
	m.hide("section:authenticator", !ssh)
	m.hide("section:jump", !m.draft.SupportsSSHJump())
	m.hide("section:network", !rustDesk)
	m.hide("section:display", android || ssh)
	m.hide("ssh-jump", !m.draft.SupportsSSHJump())
	m.renderJumpFields()
	m.renderSSHCredentials()
	m.choice("protocol-rdp", rdp)
	m.choice("protocol-vnc", vnc)
	m.choice("protocol-android", android)
	m.choice("protocol-rustdesk", rustDesk)
	m.hide("android-fields", !android)
	m.hide("android-video", !android)
	m.hide("rustdesk-fields", !rustDesk)
	m.hide("rustdesk-credentials", !rustDesk)
	m.hide("rustdesk-network", !rustDesk)
	m.hide("desktop-options", android || ssh)
	m.hide("quality-help", !rdp)
	m.hide("rdp-graphics", !rdp)
	m.hide("rdp-effects", !rdp)
	m.hide("vnc-quality-help", !vnc)
	m.hide("vnc-encoding", !vnc)
	m.hide("vnc-updates", !vnc)
	m.hide("rustdesk-quality-help", !rustDesk)
	displayTitle := "显示与共享"
	if rustDesk {
		displayTitle = "显示"
	}
	m.text("l10n-34", m.tr(displayTitle))
	m.text("section-display-label", m.tr(displayTitle))
	m.renderQuality()
	m.renderRustDeskCopyButton()
	m.hide("desktop-address-fields", !rdp && !vnc && !ssh)
	m.hide("rdp-port", !rdp)
	m.hide("vnc-port", !vnc)
	m.hide("vnc-credentials", !vnc)
	m.hide("desktop-sharing", !rdp && !vnc)
	for _, id := range []string{"rdp-credentials", "rdp-size-fields", "field-console", "l10n-38"} {
		m.hide(id, !rdp)
	}
	m.choice("android-serial", !m.draft.Wireless)
	m.choice("android-wireless", m.draft.Wireless)
	label, hint := "设备序列号", ""
	if m.draft.Wireless {
		label, hint = "无线调试地址", "192.168.1.10:5555"
	}
	m.text("android-address-label", m.tr(label))
	nameHint := "例如：办公室电脑"
	if android {
		nameHint = "例如：我的手机"
	}
	m.node("field-name").SetAttribute("placeholder", m.tr(nameHint))
	m.node("field-adb").SetAttribute("placeholder", hint)
	m.hide("android-wireless-help", !m.draft.Wireless)
}

func (m *Mod) choice(id string, selected bool) {
	class := "quality-option"
	if selected {
		class += " selected"
	}
	m.class(id, class)
	m.node(id).SetAttribute("aria-pressed", strconv.FormatBool(selected))
}

func (m *Mod) renderQuality() {
	rustDesk := m.draft.Protocol == store.RustDesk
	selected := string(rdpclient.Quality(m.draft.Quality).Normalized())
	if rustDesk {
		selected = m.draft.RustDeskQuality.Normalized().Mode
	}
	for _, mode := range []string{"smooth", "balanced", "high", rustdesk.QualityCustom} {
		m.choice("quality-"+mode, mode == selected)
	}
	m.node("quality-presets").SetAttribute("data-protocol", m.draft.Protocol)
	m.hide("quality-custom", !rustDesk)
	m.hide("rustdesk-custom-quality", !rustDesk || selected != rustdesk.QualityCustom)
	m.choice("rdp-graphics-auto", !m.draft.RDPBitmapOnly)
	m.choice("rdp-graphics-bitmap", m.draft.RDPBitmapOnly)
	effects := rdpclient.DesktopEffects(m.draft.RDPEffects).Normalized()
	m.choice("rdp-effects-auto", effects == rdpclient.EffectsAuto)
	m.choice("rdp-effects-reduced", effects == rdpclient.EffectsReduced)
	m.choice("rdp-effects-enabled", effects == rdpclient.EffectsEnabled)
	m.choice("vnc-encoding-hextile", !m.draft.VNCPreferRaw)
	m.choice("vnc-encoding-raw", m.draft.VNCPreferRaw)
}

func (m *Mod) save(c *module.Context) {
	h := m.draft
	h.Name = strings.TrimSpace(m.fields["name"])
	h.Group = strings.TrimSpace(m.fields["group"])
	switch h.Protocol {
	case store.VNC, store.SSH:
		port, _ := strconv.Atoi(strings.TrimSpace(m.fields[h.Protocol+"-port"]))
		address := strings.TrimSpace(m.fields["address"])
		if strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]") {
			address = address[1 : len(address)-1]
		}
		h = store.Host{
			ID: h.ID, Name: h.Name, Group: h.Group, Protocol: h.Protocol,
			Address: address, Port: port,
			Password: m.fields[h.Protocol+"-password"],
		}
		if h.Protocol == store.SSH {
			h.User = strings.TrimSpace(m.fields["ssh-user"])
			h.SSHKeyPath = strings.TrimSpace(m.fields["ssh-key"])
			if h.SSHKeyPath != "" {
				h.Password = m.fields["ssh-passphrase"]
			}
		} else {
			h.Clipboard, h.Quality = m.draft.Clipboard, m.draft.Quality
			h.VNCPreferRaw = m.draft.VNCPreferRaw
			if value := strings.TrimSpace(m.fields["vnc-update-rate"]); value != "" {
				rate, err := strconv.Atoi(value)
				if err != nil || rate < 0 || rate > rdpclient.MaxVNCUpdateRate {
					m.toast(i18n.NewError("请输入 0 到 120 之间的整数更新频率"))
					return
				}
				h.VNCUpdateRate = rate
			}
		}
	case store.RustDesk:
		id, err := rustdesk.NormalizeID(m.fields["rustdesk-id"])
		if err != nil {
			m.toast(err)
			return
		}
		quality := h.RustDeskQuality
		quality.ImageQuality, _ = strconv.Atoi(strings.TrimSpace(m.fields["rustdesk-image-quality"]))
		quality.FPS, _ = strconv.Atoi(strings.TrimSpace(m.fields["rustdesk-fps"]))
		normalizedQuality := quality.Normalized()
		if quality.Mode == rustdesk.QualityCustom && quality != normalizedQuality {
			m.toast(i18n.NewError("请输入范围内的整数码率比例和帧率"))
			return
		}
		h = store.Host{
			ID: h.ID, Name: h.Name, Group: h.Group, Protocol: store.RustDesk,
			Address: id, Password: m.fields["rustdesk-password"], RustDeskNetwork: m.rustDeskNetwork(),
			RustDeskQuality: normalizedQuality,
		}
	case store.Android:
		h = store.Host{ID: h.ID, Name: h.Name, Group: h.Group, Protocol: store.Android, Wireless: h.Wireless, Address: strings.TrimSpace(m.fields["adb"])}
		video, err := m.androidVideoOptions()
		if err != nil {
			m.toast(err)
			return
		}
		h.AndroidVideo = video
		if h.Wireless {
			endpoint, err := scrcpy.Endpoint(h.Address)
			if err != nil {
				m.toast(err)
				return
			}
			h.Address = endpoint
		}
	default:
		h.RustDeskNetwork = rustdesk.Network{}
		h.VNCPreferRaw, h.VNCUpdateRate = false, 0
		h.Address = strings.TrimSpace(strings.Trim(m.fields["address"], "[]"))
		h.User = strings.TrimSpace(m.fields["user"])
		h.Domain = strings.TrimSpace(m.fields["domain"])
		h.Password = m.fields["password"]
		h.Port, _ = strconv.Atoi(m.fields["port"])
		h.Width, _ = strconv.Atoi(m.fields["width"])
		h.Height, _ = strconv.Atoi(m.fields["height"])
		if h.Width < 640 || h.Width > 4096 {
			h.Width = 1600
		}
		if h.Height < 480 || h.Height > 4096 {
			h.Height = 900
		}
	}
	h.SSHJump = store.SSHJump{}
	if h.SupportsSSHJump() && m.jumpEnabled {
		port, err := strconv.Atoi(strings.TrimSpace(m.fields["jump-port"]))
		if err != nil || port < 1 || port > 65535 {
			m.toast(i18n.NewError("请检查 SSH 跳板机的地址、端口、用户名和凭据"))
			return
		}
		address := strings.TrimSpace(m.fields["jump-address"])
		if strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]") {
			address = address[1 : len(address)-1]
		}
		h.SSHJump = store.SSHJump{
			Address: address, Port: port, User: strings.TrimSpace(m.fields["jump-user"]),
			KeyPath: strings.TrimSpace(m.fields["jump-key"]), Password: m.fields["jump-password"],
		}
		if h.SSHJump.KeyPath != "" {
			h.SSHJump.Password = m.fields["jump-passphrase"]
		}
	}
	save := m.vault.SaveHost
	if h.Protocol == store.SSH {
		save = m.saveSSHHost
	}
	if err := save(h); err != nil {
		m.toast(err)
		return
	}
	m.revealLibraryHost(h.ID, h.Group)
	m.clearSecrets(c)
	m.listDirty = true
	m.route("hosts")
	if h.Protocol == store.SSH && h.SSHKeyPath == "" && h.Password != "" {
		m.showToast(m.tr("SSH 登录密码已加密保存"))
	}
}

func (m *Mod) clearSecrets(c *module.Context) {
	m.fields["password"] = ""
	m.value(c, "field-password", "")
	m.fields["rustdesk-password"] = ""
	m.value(c, "field-rustdesk-password", "")
	for _, name := range []string{"jump-password", "jump-passphrase"} {
		m.fields[name] = ""
		m.value(c, "field-"+name, "")
	}
	m.fields["vnc-password"] = ""
	m.value(c, "field-vnc-password", "")
	m.fields["ssh-password"] = ""
	m.value(c, "field-ssh-password", "")
	m.fields["ssh-passphrase"] = ""
	m.value(c, "field-ssh-passphrase", "")
	m.clearSSHAuthenticatorDraft(c)
	m.draft = store.Host{}
}

func (m *Mod) rustDeskNetwork() rustdesk.Network {
	return rustdesk.Network{
		IDServer:    strings.TrimSpace(m.fields["rustdesk-id-server"]),
		RelayServer: strings.TrimSpace(m.fields["rustdesk-relay-server"]),
		Key:         strings.TrimSpace(m.fields["rustdesk-key"]),
		ForceRelay:  m.draft.RustDeskNetwork.ForceRelay,
	}
}

func (m *Mod) renderRustDeskCopyButton() {
	label := "复制被控端配置"
	if strings.TrimSpace(m.fields["rustdesk-id-server"]) == "" {
		label = "复制中继地址"
	}
	m.text("rustdesk-copy-config", m.tr(label))
}

func (m *Mod) copyRustDeskConfig() {
	network := m.rustDeskNetwork()
	config, err := network.ClipboardText()
	if err != nil {
		m.toast(err)
		return
	}
	if m.host == nil || m.host.SetClipboardText == nil {
		m.toast(i18n.NewError("无法复制服务器配置"))
		return
	}
	message := "已复制被控端服务器配置"
	if network.IDServer == "" {
		message = "已复制中继地址"
	}
	m.host.SetClipboardText(config, func(ok bool) {
		if !ok {
			m.toast(i18n.NewError("无法复制服务器配置"))
			return
		}
		m.showToast(m.tr(message))
	})
}

func (m *Mod) toggle(id string, on bool) {
	m.node(id).SetAttribute("aria-checked", strconv.FormatBool(on))
}

func (m *Mod) settings() {
	if m.vault == nil {
		return
	}
	settings := m.vault.Settings()
	m.languageOptions()
	m.toggle("setting-reconnect", settings.Reconnect)
	m.toggle("setting-clipboard", settings.Clipboard)
	m.toggle("setting-audio", !settings.MuteAudio)
	m.renderMCPSettings(settings.MCP)
	m.renderRelaySettings()
	m.renderRelayBrowser()
	m.renderUpdate()
}

func (m *Mod) applyTheme(dark bool) {
	theme := "light"
	if dark {
		theme = "dark"
	}
	m.node("shell").SetAttribute("data-theme", theme)
	m.choice("theme-light", !dark)
	m.choice("theme-dark", dark)
}

func (m *Mod) setTheme(dark bool) {
	settings := m.vault.Settings()
	if settings.DarkTheme == dark {
		return
	}
	settings.DarkTheme = dark
	if err := m.vault.SaveSettings(settings); err != nil {
		m.toast(err)
		return
	}
	m.applyTheme(dark)
}

func (m *Mod) setting(id string) {
	settings := m.vault.Settings()
	switch id {
	case "setting-reconnect":
		settings.Reconnect = !settings.Reconnect
	case "setting-audio":
		settings.MuteAudio = !settings.MuteAudio
	case "setting-clipboard":
		settings.Clipboard = !settings.Clipboard
	}
	m.toast(m.vault.SaveSettings(settings))
	m.settings()
	m.dirty = true
}

func (m *Mod) saveSSHOTPPrompts(c *module.Context) {
	if m.page != "settings" {
		return
	}
	settings := m.vault.Settings()
	settings.SSHOTPPrompts = strings.TrimSpace(strings.ReplaceAll(m.sshOTPPromptsDraft, "\r\n", "\n"))
	if err := m.vault.SaveSettings(settings); err != nil {
		m.toast(err)
		return
	}
	m.sshOTPPromptsDraft = settings.SSHOTPPrompts
	m.value(c, "setting-ssh-otp-prompts", m.sshOTPPromptsDraft)
	m.showToast(m.tr("SSH 验证码提示已保存"))
	m.dirty = true
}

func (m *Mod) saveSSHScrollback(c *module.Context) {
	if m.page != "settings" {
		return
	}
	lines, err := strconv.Atoi(strings.TrimSpace(m.sshScrollbackDraft))
	if err != nil || lines < 1 || lines > store.MaxSSHScrollbackLines {
		m.toast(i18n.NewError("请输入 1 到 %d 之间的整数。", store.MaxSSHScrollbackLines))
		return
	}
	settings := m.vault.Settings()
	settings.SSHScrollbackLines = lines
	if err := m.vault.SaveSettings(settings); err != nil {
		m.toast(err)
		return
	}
	m.sshScrollbackDraft = strconv.Itoa(lines)
	m.value(c, "setting-ssh-scrollback", m.sshScrollbackDraft)
	for _, tab := range m.tabs {
		if tab.ssh != nil && tab.detached != nil {
			tab.target.wake()
		}
	}
	m.showToast(m.tr("SSH 滚动历史行数已保存"))
	m.dirty = true
}

func (m *Mod) renderSession() {
	m.renderToolbar()
	h, ok := m.sessionHost()
	if !ok {
		return
	}
	m.text("rdp-title", h.Name)
	switch {
	case m.relayHost != nil:
		m.text("rdp-address", h.Address+" · "+m.relayHost.conn.peer.Address)
	case h.Protocol == store.VNC:
		m.text("rdp-address", h.Endpoint())
	case h.Protocol == store.RustDesk || h.Protocol == store.Android:
		m.text("rdp-address", h.Address)
	default:
		m.text("rdp-address", h.User+"@"+h.Endpoint())
	}
	fullscreenLabel := "全屏"
	if m.fullscreen {
		fullscreenLabel = "窗口模式"
	}
	m.toolbarLabel("rdp-fullscreen", fullscreenLabel)
	status := m.status
	statusText := m.statusText(status)
	if status.State == rdpclient.StateConnected && m.mirror != nil && m.mirror.exitError != nil {
		statusText = i18n.ErrorText(m.language, m.mirror.exitError)
	} else if m.relayTabs != nil && m.relayTabs.errorText != "" {
		statusText = m.relayTabs.errorText
	}
	m.text("rdp-status", statusText)
	if status.Width > 0 && status.Height > 0 {
		m.text("rdp-size", fmt.Sprintf("%d × %d", status.Width, status.Height))
	} else {
		m.text("rdp-size", "")
	}
	m.hide("rdp-error", status.Error == nil)
	if status.Error != nil {
		m.text("rdp-error", i18n.ErrorText(m.language, status.Error))
	}
	backend := status.Decoder
	if m.mirror != nil {
		backend = m.mirror.decoder
	}
	codec := status.Codec
	if backend != "" {
		decoder := m.tr("%s 硬件解码", backend)
		if backend == "software" {
			decoder = m.tr("软件解码")
		}
		if codec != "" {
			codec += " · "
		}
		codec += decoder
	}
	m.text("rdp-codec", codec)
	m.text("rdp-rate", m.rates.label)
	m.class("rdp-frame", "rdp-frame")
	connecting := status.State == rdpclient.StateConnecting
	closed := status.State == rdpclient.StateClosed
	m.hide("rdp-overlay", !connecting && !closed)
	if connecting {
		line := m.tr("正在连接…")
		if m.mirror != nil && m.mirror.run != nil && m.mirror.run.cancelledForSwitch {
			line = m.tr("正在切换屏幕…")
		}
		m.text("rdp-overlay-text", line)
		m.hide("rdp-overlay-retry", true)
	} else if closed {
		m.text("rdp-overlay-text", m.tr("连接已断开"))
		m.hide("rdp-overlay-retry", false)
	}
}

// Launcher shortcuts use the platform command modifier. Remote windows own
// their entire keyboard stream, including shortcuts used by the remote OS.
func (m *Mod) launcherKeys(c *module.Context) {
	state, ok := c.Content().Resource[*input.State]()
	if !ok || state.CompositionHandledKey() {
		return
	}
	if state.KeyPressed(input.KeyEscape) && !state.KeyPressedDuringComposition(input.KeyEscape) {
		switch {
		case m.confirm != "":
			m.click(c, "confirm-cancel")
		case m.sidebarAddOpen:
			m.setSidebarAddMenu(false)
		case m.groupEdit != nil:
			m.cancelGroupEdit()
		case m.hostGroupPickerOpen:
			m.setHostGroupPicker(false)
			if button, ok := c.Content().HTMLControl(c.Content().Root(), "host-group-choose"); ok {
				c.Content().Focus(button)
			}
		case m.hostDrag.id != "":
			m.cancelHostDrag()
		case m.page == "edit":
			m.click(c, "edit-cancel")
		case m.page == "settings":
			m.click(c, "settings-back")
		}
		return
	}
	if m.confirm != "" {
		return
	}
	modifier := input.ModifierControl
	if runtime.GOOS == "darwin" {
		modifier = input.ModifierSuper
	}
	chord := func(key input.KeyCode) bool {
		return state.KeyPressed(key) && !state.KeyPressedDuringComposition(key) && state.KeyModifiers(key) == modifier
	}
	switch {
	case m.page == "hosts" && chord(input.KeyF):
		if field, ok := c.Content().HTMLControl(c.Content().Root(), "search"); ok {
			c.Content().Focus(field)
		}
	case m.page != "edit" && !m.relayBrowser.visible && chord(input.KeyN):
		m.edit(c, "")
	case m.page == "edit" && chord(input.KeyS):
		m.save(c)
	}
}

func (m *Mod) bindDesktopInput() {
	m.window.Keyboard.Ready = func() bool {
		return m.page == "rdp" && m.confirm == "" && m.picker == nil && !m.editingRemoteFile() && !m.remoteFileMenu && m.nativeInput() &&
			m.client.Status().State == rdpclient.StateConnected
	}
	m.window.Keyboard.OverFrame = func(x, y float32) bool {
		_, _, inside := m.remotePoint(x, y)
		return inside
	}
	m.window.Keyboard.Key = m.desktopKey
	m.window.Keyboard.Release = m.releaseDesktopInput
}

func (m *Mod) focusSessionInput(c *module.Context) error {
	fieldID, handle := "rdp-input", m.remoteKeys
	if m.ssh != nil {
		handle = m.sshKeys
	}
	native := m.nativeInput()
	if native {
		fieldID = "rdp-keyboard"
		// The native stream already forwards physical keys. Reserve keyboard
		// focus here to keep Tab and Enter away from the local toolbar.
		handle = func(*input.State) bool { return m.desktopInputActive() }
	}
	content := c.Content()
	control, ok := content.HTMLControl(content.Root(), fieldID)
	if !ok {
		return nil
	}
	if native && !m.desktopInputActive() {
		if m.window.Keyboard.Blur != nil && content.FocusedControl() == control {
			m.window.Keyboard.Blur()
		}
		return nil
	}
	if m.confirm != "" || m.picker != nil || m.editingRemoteFile() {
		return nil
	}
	if !native && !content.Has[ui.StyleOverride[ui.TextFieldStyle]](control) {
		if err := content.Insert(control, ui.StyleOverride[ui.TextFieldStyle]{}); err != nil {
			return err
		}
	}
	// HTML reconciliation can replace this control, and pointer dispatch can
	// clear its focus after the module update.
	if m.ssh != nil {
		if err := content.Insert(control, platform.TextInputKeyHandler{Press: m.recordSSHKey}); err != nil {
			return err
		}
	}
	if err := content.Insert(control, ui.TextFieldKeyHandler{Handle: handle}); err != nil {
		return err
	}
	if (m.focusInput || content.FocusedControl() != control) && content.Focus(control) {
		m.focusInput = false
	}
	return nil
}

func (m *Mod) desktopKey(code input.KeyCode, down bool) {
	if m.client == nil {
		return
	}
	key, ok := rdpclient.Scancode(code)
	if !ok {
		return
	}
	index := slices.Index(m.heldKeys, key)
	if down && index >= 0 {
		m.client.KeyDown(key, true)
		return
	}
	if down {
		if code == input.KeyV && m.window != nil && m.window.Keyboard.Active != nil {
			left, _ := rdpclient.Scancode(input.KeyLeftControl)
			right, _ := rdpclient.Scancode(input.KeyRightControl)
			if slices.Contains(m.heldKeys, left) || slices.Contains(m.heldKeys, right) {
				m.pushClipboard()
			}
		}
		m.heldKeys = append(m.heldKeys, key)
		m.client.KeyDown(key, false)
	} else if index >= 0 {
		m.heldKeys = slices.Delete(m.heldKeys, index, index+1)
		m.client.KeyUp(key)
	}
}

func (m *Mod) desktopInputActive() bool {
	return !m.nativeInput() || m.window.Keyboard.Active == nil || m.window.Keyboard.Active()
}

func (m *Mod) releaseDesktopInput() {
	m.androidComposing = false
	m.closeFilePath()
	m.finishRemoteFileRename(false)
	m.closeSSHCopyMenu()
	m.closeRemoteFileMenu()
	if m.ssh != nil {
		m.ssh.selection.dragging = false
		m.ssh.keyPresses = m.ssh.keyPresses[:0]
	}
	if m.mirror != nil && m.mirror.run != nil {
		run := m.mirror.run
		for key, code := range run.keysDown {
			run.native.Key(code, 0, false)
			delete(run.keysDown, key)
		}
		for button, down := range m.pressed {
			if down {
				run.MouseButton(button, false, m.remoteX, m.remoteY)
			}
		}
		m.pressed = [3]bool{}
	}
	if m.client == nil {
		return
	}
	for _, key := range slices.Backward(m.heldKeys) {
		m.client.KeyUp(key)
	}
	m.heldKeys = m.heldKeys[:0]
	for button, down := range m.pressed {
		if down {
			m.client.MouseButton(button, false, m.remoteX, m.remoteY)
		}
	}
	m.pressed = [3]bool{}
}

func (m *Mod) remoteKeys(state *input.State) bool {
	if m.page != "rdp" || (m.client == nil && m.mirror == nil) {
		return false
	}
	if m.confirm != "" || m.picker != nil || m.editingRemoteFile() || m.remoteFileMenu {
		return true
	}
	stateNow := m.status.State
	if m.client != nil {
		stateNow = m.client.Status().State
	}
	if stateNow != rdpclient.StateConnected {
		return true
	}
	if m.mirror != nil || (m.window != nil && m.isAndroid()) {
		return m.androidKeys(state)
	}
	handled := false
	for _, key := range rdpclient.Keycodes() {
		if state.KeyPressed(key) {
			m.desktopKey(key, true)
			handled = true
		}
		if state.KeyReleased(key) {
			m.desktopKey(key, false)
			handled = true
		}
	}
	if (state.KeyHeld(input.KeyLeftControl) || state.KeyHeld(input.KeyRightControl)) && state.KeyPressed(input.KeyV) {
		m.pushClipboard()
	}
	// Printable ASCII already travelled as a scancode, so re-sending it as
	// Unicode would type every character twice. Only characters outside that
	// range (CJK, accented letters, symbols from a composed layout) go out as
	// Unicode input.
	for _, edit := range state.TextEdits() {
		text := unicodeOnly(edit.Text)
		if text == "" {
			continue
		}
		m.client.SendText(text)
		handled = true
	}
	return handled
}

// unicodeOnly drops the characters a scancode already delivered.
func unicodeOnly(text string) string {
	var out strings.Builder
	for _, r := range text {
		if r < 0x20 || r > 0x7E {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func (m *Mod) requestConfirm(kind, title, description string, args ...any) {
	m.closeHostPicker()
	m.setSidebarAddMenu(false)
	m.cancelGroupEdit()
	m.cancelHostDrag()
	m.releaseDesktopInput()
	m.hideToolbarTooltip()
	m.confirm = kind
	m.node("confirm-modal").SetAttribute("data-kind", kind)
	m.text("confirm-title", m.tr(title))
	m.text("confirm-description", m.tr(description, args...))
	m.hide("confirm-description", description == "")
	m.text("confirm-ok", m.tr("确认"))
	m.class("confirm-ok", "danger")
	m.hide("confirm-modal", false)
}

func (m *Mod) requestHostDelete(id string) {
	if _, ok := m.findHost(id); ok {
		m.requestConfirm("delete:"+id, "删除这台主机？", "本机会移除主机及其登录凭据。")
	}
}

func (m *Mod) OnMessage(c *module.Context, message module.Message) error {
	if message.Topic != module.InputTopic {
		return nil
	}
	event, ok := message.Value[module.Input]()
	if !ok {
		return module.ErrType
	}
	if m.vault == nil {
		if event.HTMLKind == htmlui.EventClick && strings.HasPrefix(event.HTMLID, "window-") {
			m.click(c, event.HTMLID)
		}
		return nil
	}
	if m.confirm != "" && event.HTMLKind == htmlui.EventClick && !strings.HasPrefix(event.HTMLID, "confirm-") {
		return nil
	}
	switch event.HTMLKind {
	case htmlui.EventFocus:
		if event.HTMLID == "sftp-path" {
			m.beginFilePath()
		}
		if event.HTMLID == "search" && m.page == "rdp" && m.confirm == "" {
			m.route("hosts")
		}
		return nil
	case htmlui.EventInput:
		if event.HTMLID == "sftp-path" {
			m.inputFilePath(event.Value)
		} else if m.fileRename != nil && event.HTMLID == "sftp-rename-name-input" {
			m.fileRename.value = event.Value
		} else if m.fileDialog != nil && event.HTMLID == "confirm-file-name" {
			m.fileDialog.value = event.Value
		} else if m.confirm == "ssh-auth" {
			m.sshAuthInput(event.HTMLID, event.Value)
		} else {
			m.input(event.HTMLID, event.Value)
		}
		return nil
	case htmlui.EventSubmit:
		if event.HTMLID == "sftp-path" {
			m.submitFilePath(event.Value)
			return nil
		}
		if event.HTMLID == "sftp-rename-name-input" {
			m.finishRemoteFileRename(true)
			return nil
		}
		if m.fileDialog != nil && event.HTMLID == "confirm-file-name" {
			m.finishRemoteFileDialog(true)
			return nil
		}
		if event.HTMLID == "group-name-input" && m.confirm == "" {
			m.saveGroup(c)
			return nil
		}
		if m.confirm == "ssh-auth" && strings.HasPrefix(event.HTMLID, "confirm-ssh-answer-") {
			m.finishSSHAuth(c, true)
			return nil
		}
		if m.picker != nil {
			return nil
		}
		if m.page == "edit" && m.confirm == "" && m.draft.Protocol == store.SSH && event.HTMLID == "field-ssh-password" {
			m.save(c)
			return nil
		}
		if m.page == "relay" && (event.HTMLID == "relay-address" || event.HTMLID == "relay-key") {
			m.connectRelay()
			return nil
		}
		if event.HTMLID == "setting-ssh-scrollback" && m.confirm == "" {
			m.saveSSHScrollback(c)
			return nil
		}
		if event.HTMLID == "rdp-input" && m.mirror != nil {
			if run := m.mirror.run; run != nil {
				run.native.Key(66, 0, true)
				run.native.Key(66, 0, false)
			}
			m.resetInput(c)
		} else if event.HTMLID == "rdp-input" && m.client != nil && m.desktopInputActive() {
			m.client.SendSequence([]rdpclient.Key{{Scancode: 0x1C}})
			m.resetInput(c)
		}
		return nil
	case htmlui.EventClick:
		defer func() { m.popupTap = popupTap{} }()
		if event.HTMLID == "rdp-keyboard" {
			return nil
		}
		// Row buttons use the underlying tap, which identifies the input device.
		if m.isActivationRow(event.HTMLID) {
			return nil
		}
	default:
		switch event.Event.Kind {
		case scene.InputEventPress, scene.InputEventCancel:
			m.popupTap = popupTap{}
		case scene.InputEventTap:
			if event.Event.Device != input.PointerDeviceNone {
				m.popupTap = popupTap{event.HTMLID, popupPoint{event.Event.X, event.Event.Y}}
			} else {
				m.popupTap = popupTap{}
			}
		}
		if m.page == "edit" && m.jumpEnabled && m.confirm == "" && m.picker == nil &&
			event.Event.Kind == scene.InputEventPress && event.Event.Button == input.MouseRight &&
			m.jumpAddressContains(c, event.Event.X, event.Event.Y) {
			m.setHostGroupPicker(false)
			m.setSSHCredentialPicker("")
			m.openHostPicker("jump-choose", popupPoint{event.Event.X, event.Event.Y})
			return nil
		}
		if m.sidebarAddOpen && event.Event.Kind == scene.InputEventPress {
			menu, _ := m.node("sidebar-add-menu").Bounds()
			if event.HTMLID != "sidebar-add" && !containsPoint(menu, event.Event.X, event.Event.Y) {
				m.setSidebarAddMenu(false)
			}
		}
		if m.picker != nil {
			m.pickerPointer(c, event)
			return nil
		}
		if event.Event.Kind == scene.InputEventFilesDropped {
			if m.page == "edit" && m.confirm == "" && m.draft.Protocol == store.SSH {
				m.importSSHAuthenticatorImage(c, event.Event.File)
			} else {
				m.queueAndroidAPK(event.Event.File)
			}
			return nil
		}
		if m.hostDragPointer(c, event) {
			return nil
		}
		if m.page == "rdp" {
			if m.files != nil && m.remoteFilePointer(c, event.Event) {
				return nil
			}
			m.pointer(event)
		}
		if m.confirm != "" || event.Event.Kind != scene.InputEventTap || !m.activateRow(c, event, time.Now()) {
			return nil
		}
	}
	m.click(c, event.HTMLID)
	if host := c.Host(); host != nil && host.RequestRender != nil {
		host.RequestRender()
	}
	return nil
}

func (m *Mod) isActivationRow(id string) bool {
	return strings.HasPrefix(id, "connect:")
}

func (m *Mod) activateRow(c *module.Context, event module.Input, now time.Time) bool {
	const doubleClickInterval = 500 * time.Millisecond
	const doubleClickDistance = 4

	previous := m.lastRowClick
	m.lastRowClick = rowClick{}
	if !m.isActivationRow(event.HTMLID) {
		return false
	}
	tap := event.Event
	if tap.Device != input.PointerDeviceMouse && tap.Device != input.PointerDeviceTouch {
		return true
	}
	dx, dy := tap.X-previous.x, tap.Y-previous.y
	if previous.id == event.HTMLID && now.Sub(previous.at) <= doubleClickInterval &&
		dx*dx+dy*dy <= doubleClickDistance*doubleClickDistance {
		return true
	}
	if m.page == "edit" {
		m.clearSecrets(c)
	}
	m.selectLibraryHost(strings.TrimPrefix(event.HTMLID, "connect:"))
	m.listDirty = true
	if m.page != "hosts" {
		m.route("hosts")
	}
	m.dirty = true
	m.lastRowClick = rowClick{id: event.HTMLID, at: now, x: tap.X, y: tap.Y}
	return false
}

func (m *Mod) input(id, value string) {
	if id == "group-name-input" && m.groupEdit != nil {
		m.groupEdit.value = value
		return
	}
	if strings.HasPrefix(id, "field-") {
		m.fields[strings.TrimPrefix(id, "field-")] = value
		if id == "field-jump-key" {
			m.renderJumpFields()
		}
		if id == "field-ssh-key" {
			m.renderSSHCredentials()
		}
		if id == "field-ssh-authenticator" {
			m.renderSSHAuthenticator()
			m.dirty = true
		}
		if id == "field-rustdesk-id-server" {
			m.renderRustDeskCopyButton()
		}
		return
	}
	if id == "search" {
		query := strings.TrimSpace(value)
		if query != m.query {
			m.cancelGroupEdit()
			m.query = query
			m.collapsedSearchGroups = nil
			m.listDirty = true
			m.dirty = true
		}
	}
	if m.page == "settings" {
		switch id {
		case "setting-ssh-otp-prompts":
			m.sshOTPPromptsDraft = value
		case "setting-ssh-scrollback":
			m.sshScrollbackDraft = value
		case "setting-mcp-ip":
			m.mcp.ip = value
		case "setting-mcp-port":
			m.mcp.port = value
		case "setting-relay-ip":
			m.relaySettings.ip = value
		case "setting-relay-port":
			m.relaySettings.port = value
		}
	}
	if m.page == "relay" {
		switch id {
		case "relay-address":
			m.relayBrowser.address = value
		case "relay-key":
			m.relayBrowser.key = value
		}
	}
}

// pointer forwards desktop mouse input. Coordinates are mapped from the CSS
// stage box onto remote pixels, so the pointer lands where it looks.
func (m *Mod) pointer(event module.Input) {
	blocked := m.toolbarPointer(event.Event)
	if m.ssh != nil {
		m.sshPointer(event.Event, blocked)
		return
	}
	if blocked {
		return
	}
	var pointer pointerClient = m.client
	if m.mirror != nil && m.mirror.run != nil {
		pointer = m.mirror.run
	}
	if pointer == nil || m.status.State != rdpclient.StateConnected {
		return
	}
	x, y, ok := m.remotePoint(event.Event.X, event.Event.Y)
	if !ok && (event.Event.Kind == scene.InputEventRelease || event.Event.Kind == scene.InputEventCancel) {
		// Releasing outside a scaled frame must not leave a remote button down.
		x, y, ok = m.remoteX, m.remoteY, true
	}
	if !ok {
		return
	}
	m.remoteX, m.remoteY = x, y
	switch event.Event.Kind {
	case scene.InputEventMove:
		pointer.MouseMove(x, y)
	case scene.InputEventPress:
		button := int(event.Event.Button)
		if button < 0 || button >= len(m.pressed) {
			return
		}
		m.pressed[button] = true
		if m.isAndroid() && event.Event.Button == input.MouseLeft {
			m.androidTap = image.Rect(x, y, x+1, y+1)
		}
		// A tap on the frame is also how a phone gets its keyboard back; the
		// invisible text field only receives keys once it holds focus.
		m.focusInput = true
		pointer.MouseButton(button, true, x, y)
	case scene.InputEventRelease:
		button := int(event.Event.Button)
		// The engine's left-button events carry MouseLeft. Other desktop
		// buttons retain their identity in the direct native-event path.
		if button < 0 || button >= len(m.pressed) || !m.pressed[button] {
			for candidate, pressed := range m.pressed {
				if pressed {
					button = candidate
					break
				}
			}
		}
		if button >= 0 && button < len(m.pressed) && m.pressed[button] {
			pointer.MouseButton(button, false, x, y)
			m.pressed[button] = false
		}
	case scene.InputEventCancel:
		for button, pressed := range m.pressed {
			if pressed {
				pointer.MouseButton(button, false, x, y)
				m.pressed[button] = false
			}
		}
	case scene.InputEventWheel:
		notches := int(event.Event.WheelY)
		if notches == 0 {
			notches = int(-event.Event.WheelX)
			pointer.Wheel(x, y, notches, true)
			return
		}
		pointer.Wheel(x, y, notches, false)
	}
}

// frameLayout reports how the remote framebuffer is drawn inside the stage:
// the scale factor and the top-left offset of the drawn area. It must match the
// CSS the page applies, otherwise the pointer lands away from the cursor.
func (m *Mod) frameLayout() (scale, offsetX, offsetY float32, ok bool) {
	bounds, ok := m.node("rdp-stage").Bounds()
	if !ok {
		return 0, 0, 0, false
	}
	return fitSessionFrame(bounds, m.status.Width, m.status.Height)
}

// remotePoint converts a point in the HTML surface into remote framebuffer
// coordinates, or reports false when it lies outside the drawn frame.
func (m *Mod) remotePoint(x, y float32) (int, int, bool) {
	if m.overLocalUI(x, y) {
		return 0, 0, false
	}
	bounds, ok := m.node("rdp-stage").Bounds()
	if !ok {
		return 0, 0, false
	}
	scale, offsetX, offsetY, ok := m.frameLayout()
	if !ok {
		return 0, 0, false
	}
	status := m.status
	localX, localY := x-bounds.X-offsetX, y-bounds.Y-offsetY
	if localX < 0 || localY < 0 {
		return 0, 0, false
	}
	remoteX := int(localX / scale)
	remoteY := int(localY / scale)
	if remoteX >= status.Width || remoteY >= status.Height {
		return 0, 0, false
	}
	return remoteX, remoteY, true
}

func (m *Mod) resetInput(c *module.Context) { m.value(c, "rdp-input", "") }

func (m *Mod) click(c *module.Context, id string) {
	m.closeRemoteFileMenu()
	if id == "sftp-path" {
		m.beginFilePath()
		return
	}
	if index, ok := strings.CutPrefix(id, "sftp-match:"); ok {
		m.chooseFilePath(index)
		return
	}
	m.closeFilePath()
	if m.fileRename != nil {
		switch id {
		case "sftp-rename-name-input":
			return
		case "sftp-rename-save", "sftp-rename-cancel":
			m.finishRemoteFileRename(id == "sftp-rename-save")
			return
		}
		m.finishRemoteFileRename(false)
	}
	if id == "host-group-choose" {
		m.toggleHostGroupPicker(c)
		return
	}
	if group, ok := strings.CutPrefix(id, "host-group-option:"); ok {
		m.chooseHostGroup(c, group)
		return
	}
	m.setHostGroupPicker(false)
	if id == "sidebar-add" {
		m.closeHostPicker()
		if !m.sidebarAddOpen {
			m.placePopup("sidebar-add-menu", m.popupAnchor(id), compactMenuWidth, menuHeight(2))
		}
		m.setSidebarAddMenu(!m.sidebarAddOpen)
		return
	}
	m.setSidebarAddMenu(false)
	if id == "ssh-copy" {
		m.copySSHSelection()
		return
	}
	if id == "ssh-paste" {
		m.pasteSSHClipboard()
		return
	}
	if id == "new-tab" || id == "jump-choose" {
		if m.picker != nil && m.picker.trigger == id {
			m.closeHostPicker()
		} else {
			m.setSSHCredentialPicker("")
			m.openHostPicker(id, m.popupAnchor(id))
		}
		return
	}
	if hostID, ok := strings.CutPrefix(id, "pick-jump:"); ok {
		m.chooseJumpHost(c, hostID)
		return
	}
	if group, ok := strings.CutPrefix(id, "pick-group:"); ok {
		m.showPickerGroup(c, group)
		return
	}
	m.closeHostPicker()
	if strings.HasPrefix(id, "sftp-") {
		m.clickRemoteFile(c, id)
		return
	}
	if m.page == "edit" && (strings.HasPrefix(id, "nav-") || strings.HasPrefix(id, "tab:")) {
		m.clearSecrets(c)
	}
	if prefix, value, ok := strings.Cut(id, ":"); ok {
		switch prefix {
		case "pref":
			m.showPreferences(value)
			if err := c.Content().SyncHTML(); err != nil {
				m.toast(err)
				return
			}
			m.syncPreferenceFields(c, value)
		case "section":
			m.goToSection(c, value)
		case "confirm-windows":
			m.chooseWindowsSession(value)
		case "group":
			m.toggleHostGroup(value)
		case "rename-group":
			m.beginGroupEdit(c, value)
		case "android-device":
			m.selectAndroidDevice(c, value)
		case "android-key":
			m.pressAndroidButton(value)
		case "display":
			if id, err := strconv.Atoi(value); err == nil {
				m.selectDisplay(id)
			}
		case "close-app":
			m.closeAndroidAppTab(value)
		case "language":
			m.setLanguage(value)
		case "ssh-key-path":
			m.chooseSSHKey(c, value)
		case "ssh-authenticator-source":
			m.chooseSSHAuthenticator(c, value)
		case "connect", "pick-host":
			wasEditing := m.page == "edit"
			m.openHost(value)
			if wasEditing && m.page != "edit" {
				m.clearSecrets(c)
			}
			m.resetInput(c)
		case "tab", "session":
			if tab := m.tabFor(value); tab != nil {
				wasActive := tab == m.connectionTab
				m.activateTab(tab)
				if wasActive && tab.isAndroid() {
					m.selectDisplay(0)
				}
			}
		case "close":
			tab := m.tabFor(value)
			if tab == nil {
				return
			}
			if tab.isAndroid() {
				m.closeTab(value)
				return
			}
			if tab.ssh != nil {
				tab.drainSSH()
			}
			if tab.sessionStatus().State == rdpclient.StateClosed {
				m.closeTab(value)
				return
			}
			m.requestConfirm(id, "断开连接？", "远程桌面会话将关闭，未保存的工作可能丢失。")
		case "edit":
			m.edit(c, value)

		}
		return
	}
	switch id {
	case "search":
		if m.page == "rdp" {
			m.route("hosts")
		}
	case "nav-home":
		m.showRelayHosts(c, false)
	case "nav-relay":
		m.relayPage(c)
	case "relay-connect":
		m.connectRelay()
	case "relay-view":
		if m.relayBrowser.connection != nil {
			m.showRelayHosts(c, true)
		}
	case "relay-disconnect":
		m.disconnectRelay(c)
	case "sidebar-toggle":
		m.cancelGroupEdit()
		m.cancelHostDrag()
		m.sidebarCollapsed = !m.sidebarCollapsed
		m.layoutSidebar()
	case "window-close":
		if m.host != nil && m.host.RequestClose != nil {
			m.host.RequestClose()
		}
	case "window-minimize":
		if m.host != nil && m.host.Minimize != nil {
			m.host.Minimize()
		}
	case "window-maximize":
		if m.host != nil && m.host.ToggleMaximize != nil {
			m.host.ToggleMaximize()
		}
	case "detail-edit":
		m.edit(c, m.libraryHost)
	case "detail-copy":
		if m.page == "hosts" && !m.relayBrowser.visible {
			if h, ok := m.findHost(m.libraryHost); ok {
				m.openHostEditor(c, h, true)
			}
		}
	case "detail-delete":
		if m.page == "hosts" && !m.relayBrowser.visible {
			m.requestHostDelete(m.libraryHost)
		}
	case "copy-address":
		if m.page == "hosts" && m.libraryAddress != "" && m.host != nil && m.host.SetClipboardText != nil {
			m.host.SetClipboardText(m.libraryAddress, func(ok bool) {
				if ok {
					m.showToast(m.tr("已复制地址"))
				} else {
					m.toast(i18n.NewError("无法复制地址"))
				}
			})
		}
	case "settings-back":
		m.route("hosts")
	case "theme-toggle":
		m.setTheme(!m.vault.Settings().DarkTheme)
	case "detail-connect":
		m.openHost(m.libraryHost)
	case "nav-settings":
		if m.page == "settings" {
			m.route("hosts")
			return
		}
		m.settings()
		m.route("settings")
		settings := m.vault.Settings()
		m.sshOTPPromptsDraft = settings.SSHOTPPrompts
		m.sshScrollbackDraft = strconv.Itoa(settings.SSHScrollbackLines)
		if err := c.Content().SyncHTML(); err != nil {
			m.toast(err)
		}
		m.value(c, "setting-ssh-otp-prompts", m.sshOTPPromptsDraft)
		m.value(c, "setting-ssh-scrollback", m.sshScrollbackDraft)
		m.resetMCPForm(c)
		m.resetRelaySettings(c)
		m.renderRelaySettings()
		m.renderMCPSettings(m.vault.Settings().MCP)
	case "update-check":
		m.checkUpdates()
	case "update-install":
		m.installUpdate()
	case "protocol-ssh", "protocol-android", "protocol-rdp", "protocol-rustdesk", "protocol-vnc":
		switch id {
		case "protocol-rdp":
			m.draft.Protocol = ""
		case "protocol-ssh":
			if m.window == nil {
				return
			}
			m.draft.Protocol = store.SSH
		case "protocol-vnc":
			m.draft.Protocol = store.VNC
		case "protocol-android":
			if m.window == nil {
				return
			}
			m.draft.Protocol = store.Android
			m.refreshAndroidDevices()
		case "protocol-rustdesk":
			if m.window == nil || !rustDeskSupported {
				return
			}
			m.draft.Protocol = store.RustDesk
		}
		m.renderHostProtocol()
		m.goToSection(c, "basic")
	case "android-refresh":
		m.refreshAndroidDevices()
	case "android-serial", "android-wireless":
		m.draft.Wireless = id == "android-wireless"
		m.renderHostProtocol()
	case "disconnect-android":
		if m.isAndroid() && m.detached != nil && m.window.IsSession() {
			m.detached.owner.closeTab(m.selected)
		}
	case "android-back":
		m.pressAndroidButton("back")
	case "add-host", "empty-add":
		m.edit(c, "")
	case "add-group":
		m.beginGroupEdit(c, "")
	case "group-save":
		m.saveGroup(c)
	case "group-cancel":
		m.cancelGroupEdit()
	case "jump-enable":
		m.jumpEnabled = !m.jumpEnabled
		m.renderJumpFields()
	case "field-clipboard":
		m.draft.Clipboard = !m.draft.Clipboard
		m.toggle("field-clipboard", m.draft.Clipboard)
	case "ssh-key-choose", "ssh-authenticator-choose":
		m.toggleSSHCredentialPicker(strings.TrimSuffix(id, "-choose"))
	case "ssh-authenticator-import", "ssh-authenticator-remove",
		"ssh-authenticator-autofill", "ssh-authenticator-autosubmit":
		m.clickSSHAuthenticator(c, id)
	case "rustdesk-force-relay":
		m.draft.RustDeskNetwork.ForceRelay = !m.draft.RustDeskNetwork.ForceRelay
		m.toggle(id, m.draft.RustDeskNetwork.ForceRelay)
	case "rustdesk-copy-config":
		m.copyRustDeskConfig()
	case "field-console":
		m.draft.ConsoleMode = !m.draft.ConsoleMode
		m.toggle("field-console", m.draft.ConsoleMode)
	case "quality-smooth", "quality-balanced", "quality-high", "quality-custom":
		mode := strings.TrimPrefix(id, "quality-")
		if m.draft.Protocol == store.RustDesk {
			m.draft.RustDeskQuality.Mode = mode
		} else {
			m.draft.Quality = mode
		}
		m.renderQuality()
		m.dirty = true
	case "rdp-graphics-auto", "rdp-graphics-bitmap":
		m.draft.RDPBitmapOnly = id == "rdp-graphics-bitmap"
		m.renderQuality()
		m.dirty = true
	case "rdp-effects-auto", "rdp-effects-reduced", "rdp-effects-enabled":
		m.draft.RDPEffects = strings.TrimPrefix(id, "rdp-effects-")
		m.renderQuality()
		m.dirty = true
	case "vnc-encoding-hextile", "vnc-encoding-raw":
		m.draft.VNCPreferRaw = id == "vnc-encoding-raw"
		m.renderQuality()
		m.dirty = true
	case "edit-save":
		m.save(c)
	case "edit-back", "edit-cancel":
		m.clearSecrets(c)
		m.route("hosts")
	case "edit-delete":
		if m.page == "edit" {
			m.requestHostDelete(m.draft.ID)
		}
	case "rdp-fullscreen":
		m.toggleFullscreen()
		m.focusInput = true
	case "rdp-toolbar-toggle":
		m.hideToolbarTooltip()
		m.toolbar.collapsed = !m.toolbar.collapsed
		m.renderToolbar()
		m.focusInput = true
	case "rdp-keys-toggle":
		m.hideToolbarTooltip()
		m.toolbar.keys = !m.toolbar.keys
		m.renderToolbar()
		m.focusInput = true
	case "rdp-audio-toggle":
		if m.canPlayAudio() {
			m.sound.Toggle()
			if client, ok := m.client.(*relayDesktop); ok {
				client.muteAudio(m.sound.Muted())
			}
			m.hideToolbarTooltip()
			m.renderToolbar()
			m.focusInput = true
		}
	case "rdp-info-toggle":
		m.hideToolbarTooltip()
		m.toolbar.info = !m.toolbar.info
		m.renderToolbar()
		m.focusInput = true
	case "rdp-reconnect", "rdp-overlay-retry":
		m.retryConnection()
	case "confirm-cancel":
		if m.confirm == "windows-session" {
			m.finishWindowsSession("")
			return
		}
		if m.fileDialog != nil {
			m.finishRemoteFileDialog(false)
			return
		}
		if m.confirm == "jump-trust" {
			m.answerJumpPrompt(false)
		}
		if m.confirm == "ssh-auth" {
			m.finishSSHAuth(c, false)
			return
		}
		if m.confirm == "ssh-trust" {
			m.ssh.fingerprint = ""
			m.ssh.trust <- false
		}
		m.hide("confirm-modal", true)
		m.confirm = ""
	case "confirm-ok":
		if m.confirm == "windows-session" {
			return
		}
		if m.fileDialog != nil {
			m.finishRemoteFileDialog(true)
		} else if m.confirm == "ssh-auth" {
			m.finishSSHAuth(c, true)
		} else {
			m.confirmed(c)
		}
	case "confirm-ssh-fill":
		m.fillSSHAuthCode(c)
	case "theme-light", "theme-dark":
		m.setTheme(id == "theme-dark")
	case "setting-reconnect", "setting-clipboard", "setting-audio":
		m.setting(id)
	case "setting-ssh-otp-save":
		m.saveSSHOTPPrompts(c)
	case "setting-ssh-scrollback-save":
		m.saveSSHScrollback(c)
	case "setting-relay-action":
		m.toggleRelay(c)
	case "setting-relay-show-key":
		r := &m.relaySettings
		r.showKey = r.server != nil && !r.showKey
		key := ""
		if r.showKey {
			key = r.key
		}
		m.value(c, "setting-relay-key", key)
		m.renderRelaySettings()
	case "setting-relay-copy":
		if m.relaySettings.server != nil && m.host != nil && m.host.SetClipboardText != nil {
			m.host.SetClipboardText(m.relaySettings.key, func(ok bool) {
				if ok {
					m.showToast(m.tr("已复制连接密钥"))
				}
			})
		}
	case "setting-mcp-enabled":
		m.mcp.enabled = !m.mcp.enabled
		m.toggle(id, m.mcp.enabled)
	case "setting-mcp-save":
		m.saveMCP(c)
	case "setting-mcp-token-toggle":
		m.mcp.showToken = !m.mcp.showToken
		m.renderMCPSettings(m.vault.Settings().MCP)
	case "setting-mcp-copy":
		m.copyMCPToken()
	case "key-cad":
		m.client.SendSequence(rdpclient.CtrlAltDelete)
		m.focusInput = true
	case "key-alt-tab":
		m.client.SendSequence(rdpclient.AltTab)
		m.focusInput = true
	case "key-win":
		m.client.SendSequence(rdpclient.Win)
		m.focusInput = true
	case "key-esc":
		m.client.SendSequence(rdpclient.Escape)
		m.focusInput = true
	case "key-tab":
		m.client.SendSequence([]rdpclient.Key{{Scancode: 0x0F}})
		m.focusInput = true
	case "key-enter":
		m.client.SendSequence([]rdpclient.Key{{Scancode: 0x1C}})
		m.focusInput = true
	case "key-backspace":
		m.client.SendSequence([]rdpclient.Key{{Scancode: 0x0E}})
		m.focusInput = true
	}
}

func (m *Mod) toggleFullscreen() {
	if m.window.IsSession() || (m.window != nil && m.window.OpenFullscreen != nil) {
		m.window.FullscreenAction()
		return
	}
	if m.host == nil || m.host.ToggleFullscreen == nil {
		return
	}
	m.releaseDesktopInput()
	m.releaseMouseCapture()
	m.host.ToggleFullscreen()
	m.setFullscreen(!m.fullscreen)
}

func (m *Mod) releaseMouseCapture() {
	if m.host != nil && m.host.SetMouseCaptured != nil {
		m.host.SetMouseCaptured(false)
	}
}

func (m *Mod) setFullscreen(fullscreen bool) {
	if m.fullscreen == fullscreen {
		return
	}
	m.fullscreen = fullscreen
	label := "全屏"
	if m.fullscreen {
		label = "窗口模式"
	}
	m.toolbarLabel("rdp-fullscreen", label)
	icon := "fullscreen"
	if m.fullscreen {
		icon = "window"
	}
	setThemedIcon(m.node("rdp-fullscreen"), "rdp-fullscreen-icon", "toolbar-"+icon)
	m.renderToolbar()
	m.syncResolution()
	m.dirty = true
}

// Native surface dimensions include Retina/HiDPI pixels. The fullscreen
// transition may finish asynchronously, so Update keeps the request current.
func (m *Mod) syncResolution() {
	if m.client == nil {
		return
	}
	width, height := m.desktopResolution()
	if width > 0 && height > 0 {
		m.client.ResizeDesktop(width, height)
	}
}

func (m *Mod) desktopResolution() (int, int) {
	if m.fullscreen && m.host != nil {
		if m.host.Context != nil && m.host.Context.Width > 0 && m.host.Context.Height > 0 {
			return m.host.Context.Width, m.host.Context.Height
		}
		if m.host.GetViewport != nil {
			if width, height := m.host.GetViewport(); width > 0 && height > 0 {
				return width, height
			}
		}
	}
	if h, ok := m.sessionHost(); ok {
		return m.sessionQuality.Resolution(h.Resolution())
	}
	return 0, 0
}

func (m *Mod) confirmed(c *module.Context) {
	switch id, deleting := strings.CutPrefix(m.confirm, "delete:"); {
	case m.confirm == "jump-trust":
		m.answerJumpPrompt(true)
	case m.confirm == "ssh-trust":
		m.ssh.fingerprint = ""
		m.ssh.trust <- true
	case deleting:
		if err := m.vault.DeleteHost(id); err != nil {
			m.toast(err)
			break
		}
		m.closeTab(id)
		if m.libraryHost == id {
			m.libraryHost = ""
		}
		m.clearSecrets(c)
		m.listDirty = true
		m.route("hosts")
	default:
		if id, ok := strings.CutPrefix(m.confirm, "close:"); ok {
			m.closeTab(id)
		}
	}
	m.confirm = ""
	m.hide("confirm-modal", true)
	m.dirty = true
}

// Destroy releases the session and the GPU texture. The frame provider is put
// back so a remount starts from the project provider instead of a disposed one.
func (m *Mod) Destroy(c *module.Context) error {
	m.closeMCP()
	m.closeRelay()
	if m.relayBrowser.cancel != nil {
		m.relayBrowser.cancel()
	}
	if m.relayBrowser.connection != nil {
		m.relayBrowser.connection.cancel()
	}
	if m.updates.timer != nil {
		m.updates.timer.Stop()
	}
	if m.updates.cancel != nil {
		m.updates.cancel()
	}
	if m.android.cancel != nil {
		m.android.cancel()
	}
	m.releaseDesktopInput()
	if m.images != nil && m.library.frame != nil {
		m.images.Provider = m.library.frame.previous
	}
	if m.window.IsSession() && m.connectionTab != &m.library {
		m.connectionTab.frame.releaseAppIcons()
		m.connectionTab.frame.releaseTexture()
	}
	for _, tab := range m.tabs {
		if tab.detached != nil {
			tab.detached.discard = true
			tab.detached.Close()
		} else {
			tab.close()
		}
	}
	m.tabs = nil
	m.library.close()
	return nil
}
