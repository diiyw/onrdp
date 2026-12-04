package app

import (
	"slices"
	"strconv"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"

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

func (m *Mod) openHost(id string) {
	if tab := m.tabFor(id); tab != nil {
		m.activateTab(tab)
		return
	}
	h, ok := m.findHost(id)
	if !ok {
		return
	}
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
	tab := &connectionTab{
		selected:   id,
		badgeColor: m.nextBadgeColor(),
		frame:      &frameTexture{tabID: store.NewID(), previous: m.library.frame.previous},
	}
	if bar, ok := m.node("titlebar").Bounds(); ok && bar.Width < 520 {
		tab.toolbar.collapsed = true
	}
	tab.target.bind(m.host)
	m.tabs = append(m.tabs, tab)
	m.activateTab(tab)
	m.startConnection(h)
	m.updateInputControl()
	m.renderToolbar()
}

func (m *Mod) startConnection(h store.Host) {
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
	m.libraryHost = tab.selected
	m.route("rdp")
	m.revealTab = true
	if tab.mirror != nil {
		m.renderDisplays()
	}
	m.renderSession()
}

func (m *Mod) useTab(tab *connectionTab) {
	m.connectionTab = tab
	tab.frame.previous = m.library.frame.previous
	tab.frame.restoreTexture()
	if m.images != nil {
		m.images.Provider = tab.frame
	}
	m.node("rdp-frame").SetAttribute("src", tab.frame.Source())
	m.syncSSHStageBackground()
}

func (tab *connectionTab) close() {
	if tab.client != nil {
		tab.client.Close()
	}
	if tab.mirror != nil {
		tab.mirror.close()
	}
	if tab.ssh != nil {
		tab.ssh.close()
	}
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
	return m.window != nil && m.window.Keyboard.Ready != nil && m.client != nil
}

func (m *Mod) updateInputControl() {
	native := m.nativeInput()
	m.hide("rdp-input", native)
	m.hide("rdp-keyboard", !native)
}

func (m *Mod) layoutSidebar() {
	visible := m.page != "rdp" && !m.sidebarCollapsed
	m.hide("sidebar", !visible)
	m.hide("sidebar-toggle", m.page == "rdp")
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
	item, ok := m.root.FindByID("tab-item:" + m.selected)
	bounds, laidOut := item.Bounds()
	if !ok || !laidOut {
		return
	}
	m.revealTab = false
	content := c.Content()
	list, _ := content.HTMLNode(content.Root(), "tab-list")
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
