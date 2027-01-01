package app

import (
	"slices"
	"strconv"
	"time"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"

	"onrdp/internal/audio"
	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

func (m *Mod) tabFor(hostID string) *connectionTab {
	for _, tab := range m.tabs {
		if tab.selected == hostID {
			return tab
		}
	}
	return nil
}

// Background tabs may still display a snapshot from before the session ended.
func (tab *connectionTab) sessionStatus() rdpclient.Snapshot {
	if tab.client != nil {
		return tab.client.Status()
	}
	if tab.mirror != nil && tab.mirror.run != nil {
		run := tab.mirror.run
		if run.cancelledForSwitch || tab.mirror.exits[run.display] != nil {
			return rdpclient.Snapshot{State: rdpclient.StateConnecting}
		}
		if done, err := run.native.State(); done {
			return rdpclient.Snapshot{State: rdpclient.StateClosed, Error: err}
		}
		width, height := run.native.FrameSize()
		if width > 0 && height > 0 {
			return rdpclient.Snapshot{State: rdpclient.StateConnected, Width: width, Height: height}
		}
		return rdpclient.Snapshot{State: rdpclient.StateConnecting}
	}
	return tab.status
}

func (m *Mod) openHost(id string) {
	if tab := m.tabFor(id); tab != nil {
		m.activateTab(tab)
		return
	}
	h, local := m.findHost(id)
	var remote *relayHost
	if local {
		switch {
		case h.Protocol == store.Android && m.window == nil:
			m.toast(i18n.NewError("Android 投屏仅适用于桌面版"))
			return
		case h.Protocol == store.SSH && m.window == nil:
			m.toast(i18n.NewError("SSH 终端仅适用于桌面版"))
			return
		case h.Protocol == store.RustDesk && (m.window == nil || !rustDeskSupported):
			m.toast(i18n.NewError("当前平台不支持 RustDesk 连接"))
			return
		}
	} else {
		remote = m.findRelayHost(id)
		if remote == nil {
			return
		}
	}
	tab := &connectionTab{
		sound:      audio.NewControl(m.vault.Settings().MuteAudio),
		selected:   id,
		relayHost:  remote,
		badgeColor: m.nextBadgeColor(),
		frame:      &frameTexture{tabID: store.NewID(), previous: m.library.frame.previous},
	}
	if bar, ok := m.node("titlebar").Bounds(); ok && bar.Width < 520 {
		tab.toolbar.collapsed = true
	}
	tab.target.bind(m.host)
	m.tabs = append(m.tabs, tab)
	m.activateTab(tab)
	if remote == nil {
		m.startConnection(h)
	} else {
		m.startRelaySession(remote)
	}
	m.updateInputControl()
	m.renderToolbar()
}

func (m *Mod) startConnection(h store.Host) {
	if m.ssh == nil {
		m.closeFiles()
	}
	if h.Protocol == store.Android {
		m.startAndroid(h)
		return
	}
	if h.Protocol != store.SSH {
		m.releaseDesktopInput()
		if m.client != nil {
			m.client.Close()
		}
		wake := m.target.wake
		if h.Protocol == store.RustDesk {
			m.client = newRustDeskClient(wake, h.RustDeskNetwork, h.RustDeskQuality)
		} else {
			m.client = rdpclient.New(wake)
		}
	}
	m.connect(h)
}

func (m *Mod) retryConnection() {
	if m.relayHost != nil {
		m.startRelaySession(m.relayHost)
		m.dirty = true
		return
	}
	h, found := m.findHost(m.selected)
	if m.mirror != nil {
		if found {
			m.mirror.host.AndroidVideo = h.AndroidVideo
		}
		m.restartMirror()
	} else if found {
		m.startConnection(h)
		m.dirty = true
	}
}

func (m *Mod) activateTab(tab *connectionTab) {
	if child := tab.detached; child != nil && child.DesktopWindow != m.window {
		if child.Activate != nil {
			child.Activate()
		} else if child.RequestClose != nil {
			// Compositors without a window activation API can return the
			// session to the window the user is already interacting with.
			child.Close()
		}
		return
	}
	m.releaseDesktopInput()
	m.useTab(tab)
	if tab.ssh != nil {
		tab.ssh.cursorBlinkAt = time.Time{}
	}
	m.selectLibraryHost(tab.selected)
	m.route("rdp")
	m.revealTab = true
	if tab.androidTabs() != nil {
		m.renderDisplays()
	}
	m.renderSession()
}

func (m *Mod) useTab(tab *connectionTab) {
	if old := m.connectionTab; old != nil && old != tab && old.detached == nil && old.frame != nil {
		if old != &m.library && slices.Contains(m.tabs, old) && old.sessionStatus().State == rdpclient.StateConnected {
			old.preview = m.library.frame.capturePreview(old.frame)
		}
		old.hideFrame()
	}
	m.library.frame.releasePreview(tab.preview)
	tab.preview = ""
	m.connectionTab = tab
	m.renderToast()
	tab.frame.previous = m.library.frame.previous
	if m.images != nil {
		m.images.Provider = tab.frame
	}
	// Repaint discarded frames immediately, even on a static desktop with
	// no more protocol notifications coming.
	if tab.frame.version != 0 && tab.frame.buffer == nil {
		if tab.ssh != nil {
			m.paintSSH()
		} else {
			m.flushFrame()
		}
	} else {
		tab.frame.restoreTexture()
	}
	m.node("rdp-frame").SetAttribute("src", tab.frame.Source())
	m.syncSSHStageBackground()
}

// Keep the protocol framebuffer or terminal cells while a tab is hidden.
// A detached window still needs its own display, and streaming clients that
// cannot replay an idle frame need their last CPU image for restoration.
func (tab *connectionTab) hideFrame() {
	if tab.ssh != nil {
		tab.ssh.screen = nil
		tab.ssh.repaint = true
		tab.frame.dropFrame()
	} else if _, ok := tab.client.(bufferedDesktop); ok {
		tab.frame.dropFrame()
	} else {
		tab.frame.releaseTexture()
	}
}

func (tab *connectionTab) close() {
	if tab.files != nil {
		tab.files.stop()
	}
	if tab.client != nil {
		tab.client.Close()
	}
	if tab.mirror != nil {
		tab.mirror.close()
	}
	if tab.ssh != nil {
		tab.ssh.close()
	}
	tab.closeFiles()
	if tab.frame != nil {
		tab.frame.Dispose()
	}
}

func (m *Mod) closeTab(id string) {
	tab := m.tabFor(id)
	if tab == nil {
		return
	}
	i := slices.Index(m.tabs, tab)
	m.library.frame.releasePreview(tab.preview)
	m.tabs = slices.Delete(m.tabs, i, i+1)
	if tab == m.connectionTab {
		m.showOtherTab(min(i, len(m.tabs)-1))
	}
	if child := tab.detached; child != nil {
		child.discard = true
		child.Close()
	} else {
		tab.close()
	}
	m.listDirty = true
	m.dirty = true
}

func (m *Mod) nativeInput() bool {
	return m.window != nil && m.window.Keyboard.Ready != nil && m.client != nil && !m.isAndroid()
}

func (m *Mod) updateInputControl() {
	native := m.nativeInput()
	m.hide("rdp-input", native)
	m.hide("rdp-keyboard", !native)
}

func (m *Mod) layoutSidebar() {
	library := m.page == "hosts" || m.page == "relay"
	visible := library && !m.sidebarCollapsed
	m.hide("sidebar", !visible)
	m.hide("sidebar-toggle", !library)
	m.hide("theme-toggle", m.page == "rdp")
	m.node("shell").SetAttribute("data-sidebar", strconv.FormatBool(visible))
	m.node("sidebar-toggle").SetAttribute("aria-expanded", strconv.FormatBool(visible))
	label := "收起侧栏"
	if m.sidebarCollapsed {
		label = "展开侧栏"
	}
	m.toolbarLabel("sidebar-toggle", label)
}

func (m *Mod) configureWindowControls(osName string) {
	if osName == "darwin" {
		m.node("titlebar").SetAttribute("data-window-controls", "native")
		return
	}
	m.hide("window-controls", false)
	m.node("titlebar").SetAttribute("data-window-controls", "right")
	if osName == "windows" && m.window != nil && !m.window.IsSession() {
		m.window.SetFrameVisible = func(visible bool) {
			m.node("shell").SetAttribute("data-window-frame", strconv.FormatBool(visible))
			if m.host.RequestRender != nil {
				m.host.RequestRender()
			}
		}
	}
}

func (m *Mod) titleDragRegion(x, y float64) bool {
	if m.confirm != "" || m.picker != nil {
		return false
	}
	rect, ok := m.node("title-drag").Bounds()
	return ok && containsPoint(rect, float32(x), float32(y))
}

// Wait for the newly inserted tab to acquire layout bounds before scrolling it into view.
func (m *Mod) revealActiveTab(c *module.Context) {
	if m.page != "rdp" {
		m.revealTab = false
		return
	}
	listID, itemID := "tab-list", "tab-item:"+m.selected
	if tabs := m.androidTabs(); tabs != nil && (tabs.display != 0 || m.window.IsSession()) && !m.toolbar.collapsed {
		listID, itemID = "android-tabs", "display-item:"+strconv.Itoa(tabs.display)
	}
	item, ok := m.root.FindByID(itemID)
	bounds, laidOut := item.Bounds()
	if !ok || !laidOut {
		return
	}
	m.revealTab = false
	content := c.Content()
	list, _ := content.HTMLNode(content.Root(), listID)
	area, scrollable := list.ScrollContainer()
	if !scrollable {
		return
	}
	scroll := content.Mut[scene.UIScroll](area)
	if scroll == nil {
		return
	}
	viewport, _ := list.Bounds()
	left := bounds.X - viewport.X
	// Negative scroll positions translate the strip to the left.
	offset := max(left+bounds.Width-viewport.Width, min(-scroll.Position[0], left))
	scroll.Position[0] = -max(0, min(offset, scroll.ContentSize.X()-scroll.ViewportSize.X()))
}
