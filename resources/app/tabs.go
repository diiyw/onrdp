package app

import (
	"slices"
	"strconv"
	"time"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"

	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/scrcpy"
	"onrdp/internal/store"
)

type tabCloseMenu struct {
	tab     *connectionTab
	display scrcpy.Display
	focus   bool
}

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
		if run.cancelledForSwitch || run == tab.mirror.exitRun {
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

func (m *Mod) openTabCloseMenu(c *module.Context, tab *connectionTab) {
	m.releaseDesktopInput()
	m.hideToolbarTooltip()
	display, _ := displayByID(tab.mirror.displays, tab.mirror.display)
	display.ID = tab.mirror.display
	m.tabCloseMenu = &tabCloseMenu{tab: tab, display: display, focus: true}

	m.placePopup("tab-close-menu", m.popupAnchor(c, "close:"+tab.selected), compactMenuWidth, menuHeight(2))
	m.hide("tab-close-dismiss", false)
	m.hide("tab-close-menu", false)
}

func (m *Mod) dismissTabCloseMenu() {
	if m.tabCloseMenu != nil {
		m.tabCloseMenu = nil
		m.hide("tab-close-dismiss", true)
		m.hide("tab-close-menu", true)
	}
}

func (m *Mod) exitTabApp(menu *tabCloseMenu) {
	tab := menu.tab
	mirror := tab.mirror
	if mirror == nil || mirror.display != menu.display.ID {
		m.showToast(m.tr("当前应用已切换"))
		return
	}
	current, _ := displayByID(mirror.displays, mirror.display)
	if current.App != menu.display.App || current.TaskID != menu.display.TaskID {
		m.showToast(m.tr("当前应用已切换"))
		return
	}
	if tab != m.connectionTab {
		m.activateTab(tab)
	}
	if !m.closeAndroidAppScreen() {
		m.showToast(m.tr("无法识别可单独关闭的应用任务"))
	}
}

func (m *Mod) closeTab(id string) {
	tab := m.tabFor(id)
	if tab == nil {
		return
	}
	if m.tabCloseMenu != nil && m.tabCloseMenu.tab == tab {
		m.dismissTabCloseMenu()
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
	if m.confirm != "" || m.picker != nil || m.tabCloseMenu != nil {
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
