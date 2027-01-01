package app

import (
	"fmt"
	"strconv"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
	htmlui "github.com/onix-engine/onix/ui/html"
	"onrdp/internal/rdpclient"
)

type tabToolbar struct{ collapsed, keys, info bool }

type floatingToolbar struct {
	width              int
	displayTabs        int
	x, y, grabX, grabY float32
	positioned         bool
	dragging           bool
	tooltip            toolbarTooltip
	renderedTooltip    toolbarTooltip
}

type toolbarTooltip struct {
	text string
	x, y float32
}

var toolbarLabels = []struct{ id, key string }{
	{"rdp-drag", "移动工具条"},
	{"rdp-toolbar-toggle", "收起工具条"},
	{"android-back", "返回"},
	{"android-key:home", "主屏幕"},
	{"android-key:recents", "最近任务"},
	{"android-key:volume-down", "音量减"},
	{"android-key:volume-up", "音量加"},
	{"android-key:power", "电源"},
	{"rdp-info-toggle", "连接信息"},
	{"rdp-audio-toggle", "关闭声音"},
	{"rdp-fullscreen", "全屏"},
	{"rdp-reconnect", "重连"},
	{"sftp-toggle", "远程文件"},
	{"rdp-keys-toggle", "远程快捷键"},
	{"key-cad", "Ctrl+Alt+Del"},
	{"key-alt-tab", "Alt+Tab"},
	{"key-win", "Win"},
	{"key-esc", "Esc"},
	{"key-tab", "Tab"},
	{"key-enter", "Enter"},
	{"key-backspace", "退格"},
	{"sftp-move-selected", "移动"},
	{"sftp-delete-selected", "删除"},
	{"sftp-all", "全选"},
	{"sftp-multi", "多选"},
	{"sftp-home", "主目录"},
	{"sftp-refresh", "刷新"},
	{"sftp-close", "关闭文件面板"},
	{"sftp-up", "上一级"},
	{"sftp-upload-button", "上传文件"},
	{"sftp-mkdir-button", "新建文件夹"},
	{"sftp-cancel", "取消"},
	{"sftp-prev", "上一页"},
	{"sftp-next", "下一页"},
}

func (m *Mod) toolbarLabel(id, key string) {
	label := m.tr(key)
	m.node(id).SetAttribute("aria-label", label)
	m.node(id).SetAttribute("title", label)
}

// Onix renders SVG images as textures. Switch both variants when an action changes.
func setThemedIcon(root module.HTMLNode, id, name string) {
	light, _ := root.FindByID(id)
	dark, _ := root.FindByID(id + "-dark")
	light.SetAttribute("src", "icons/"+name+".svg")
	dark.SetAttribute("src", "icons/"+name+"-dark.svg")
}

func (m *Mod) canPlayAudio() bool {
	return m.sound != nil && m.status.AudioAvailable && m.status.State != rdpclient.StateClosed && m.ssh == nil
}

func (m *Mod) renderToolbar() {
	label := "收起工具条"
	if m.toolbar.collapsed {
		label = "展开工具条"
	}
	icon := "chevron"
	// Collapsing points right in the title bar and left in fullscreen.
	if m.fullscreen != m.toolbar.collapsed {
		icon = "back"
	}
	// Explicit width keeps the native flex layout from shrinking nested icon buttons to zero.
	showAudio := m.canPlayAudio()
	count := 1
	session := m.window.IsSession()
	if session {
		count++
	}
	if !m.toolbar.collapsed {
		count += 2 // Information and reconnect.
		if showAudio {
			count++
		}
		if m.host == nil || m.host.ToggleFullscreen != nil {
			count++
		}
		if m.client != nil || m.mirror != nil {
			count++
		}
		if m.hasRemoteFiles() {
			count++
		}
	}
	m.floatingToolbar.width = count*28 + (count-1)*2
	m.hide("rdp-drag", !session)
	m.layoutToolbar()
	m.toolbarLabel("rdp-toolbar-toggle", label)
	m.node("rdp-toolbar-toggle").SetAttribute("aria-expanded", strconv.FormatBool(!m.toolbar.collapsed))
	setThemedIcon(m.node("rdp-toolbar-toggle"), "rdp-toolbar-toggle-icon", icon)
	m.hide("rdp-tools", m.toolbar.collapsed)
	m.hide("rdp-audio-toggle", !showAudio)
	if showAudio {
		action, image := "关闭声音", "toolbar-sound"
		if m.sound.Muted() {
			action, image = "开启声音", "toolbar-muted"
		}
		m.toolbarLabel("rdp-audio-toggle", action)
		setThemedIcon(m.node("rdp-audio-toggle"), "rdp-audio-icon", image)
	}
	m.renderRemoteFiles()
	m.hide("android-tabs", m.androidTabs() == nil || m.floatingToolbar.displayTabs == 0)
	android := m.isAndroid()
	showKeys := !m.toolbar.collapsed && m.toolbar.keys && m.ssh == nil
	m.hide("rdp-keys-toggle", m.ssh != nil || (m.client == nil && m.mirror == nil))
	m.hide("tool-panels", m.page != "rdp" || (!showKeys && (m.toolbar.collapsed || !m.toolbar.info)))
	m.hide("l10n-43", !showKeys || android)
	m.hide("android-keys", !showKeys || !android)
	if android {
		m.toolbarLabel("rdp-keys-toggle", "安卓按键")
		m.node("rdp-keys-toggle").SetAttribute("aria-controls", "android-keys")
	} else {
		m.toolbarLabel("rdp-keys-toggle", "远程快捷键")
		m.node("rdp-keys-toggle").SetAttribute("aria-controls", "l10n-43")
	}
	m.hide("rdp-info", m.toolbar.collapsed || !m.toolbar.info)
	m.node("rdp-keys-toggle").SetAttribute("aria-pressed", strconv.FormatBool(m.toolbar.keys))
	m.node("rdp-info-toggle").SetAttribute("aria-pressed", strconv.FormatBool(m.toolbar.info))
	dot := "rdp-dot"
	if m.status.State == rdpclient.StateConnected {
		dot += " live"
	} else if m.status.State == rdpclient.StateClosed {
		dot += " closed"
	}
	m.class("rdp-dot", dot)
}

func (m *Mod) layoutToolbar() {
	bar := m.node("rdp-toolbar")
	position := &m.floatingToolbar
	width := position.width
	if m.androidTabs() != nil && position.displayTabs > 0 && !m.toolbar.collapsed {
		page, _ := m.node("shell").Bounds()
		tabsWidth := min(120*position.displayTabs, max(56, int(page.Width*.30)))
		m.node("android-tabs").SetAttribute("style", fmt.Sprintf("width:%dpx", tabsWidth))
		width += tabsWidth + 2
	}
	style := fmt.Sprintf("width:%dpx", width)
	if !position.positioned {
		bar.SetAttribute("style", style)
	} else {
		page, _ := m.node("shell").Bounds()
		bounds, _ := bar.Bounds()
		position.x = max(0, min(position.x, page.Width-float32(width)))
		position.y = max(0, min(position.y, page.Height-bounds.Height))
		bar.SetAttribute("style", fmt.Sprintf("%s;left:%.2fpx;top:%.2fpx;right:auto", style, position.x, position.y))
	}

	panel := m.node("tool-panels")
	panelBounds, panelVisible := panel.Bounds()
	if !position.positioned {
		panel.RemoveAttribute("style")
	} else if panelVisible {
		page, _ := m.node("shell").Bounds()
		bounds, _ := bar.Bounds()
		left := max(0, min(position.x+float32(width)-panelBounds.Width, page.Width-panelBounds.Width))
		top := position.y + bounds.Height + 4
		if top+panelBounds.Height > page.Height {
			top = max(0, position.y-panelBounds.Height-4)
		}
		panel.SetAttribute("style", fmt.Sprintf("left:%.2fpx;top:%.2fpx;right:auto", left, top))
	}
}

func containsPoint(rect htmlui.Rect, x, y float32) bool {
	return rect.Width > 0 && rect.Height > 0 && x >= rect.X && y >= rect.Y && x < rect.X+rect.Width && y < rect.Y+rect.Height
}

func (m *Mod) overLocalUI(x, y float32) bool {
	if m.confirm != "" || m.picker != nil || m.floatingToolbar.dragging {
		return true
	}
	for _, id := range []string{"titlebar", "rdp-toolbar", "tool-panels", "sidebar", "sidebar-toggle", "sftp-panel"} {
		if r, ok := m.node(id).Bounds(); ok && containsPoint(r, x, y) {
			return true
		}
	}
	return false
}

func (m *Mod) toolbarPointer(event scene.InputEvent) bool {
	position := &m.floatingToolbar
	if position.dragging {
		switch event.Kind {
		case scene.InputEventMove:
			page, _ := m.node("shell").Bounds()
			position.x, position.y = event.X-page.X-position.grabX, event.Y-page.Y-position.grabY
			position.positioned = true
			m.layoutToolbar()
		case scene.InputEventRelease:
			if event.Button == input.MouseLeft {
				position.dragging = false
			}
		case scene.InputEventCancel:
			position.dragging = false
		}
		return true
	}
	if m.confirm != "" {
		m.hideToolbarTooltip()
		return false // pointer() still releases any remote button held before the dialog.
	}
	if m.window.IsSession() && event.Kind == scene.InputEventPress && event.Button == input.MouseLeft {
		handle, _ := m.node("rdp-drag").Bounds()
		if containsPoint(handle, event.X, event.Y) {
			m.releaseDesktopInput()
			bar, _ := m.node("rdp-toolbar").Bounds()
			position.grabX, position.grabY = event.X-bar.X, event.Y-bar.Y
			position.dragging = true
			m.hideToolbarTooltip()
			return true
		}
	}
	if event.Kind == scene.InputEventMove || event.Kind == scene.InputEventEnter {
		m.updateToolbarTooltip(event.X, event.Y)
	} else {
		m.hideToolbarTooltip()
	}
	// Releasing a remote drag over the toolbar must release its remote button.
	if event.Kind == scene.InputEventRelease || event.Kind == scene.InputEventCancel {
		for _, pressed := range m.pressed {
			if pressed {
				return false
			}
		}
	}
	return m.overLocalUI(event.X, event.Y)
}

// Onix treats title as metadata, so provide a rendered hover hint as well.
func (m *Mod) updateToolbarTooltip(x, y float32) {
	m.hideToolbarTooltip()
	if !m.overLocalUI(x, y) {
		return
	}
	for _, item := range toolbarLabels {
		bounds, ok := m.node(item.id).Bounds()
		if !ok || !containsPoint(bounds, x, y) {
			continue
		}
		label := item.key
		if item.id == "rdp-toolbar-toggle" && m.toolbar.collapsed {
			label = "展开工具条"
		} else if item.id == "rdp-audio-toggle" && m.sound.Muted() {
			label = "开启声音"
		} else if item.id == "rdp-fullscreen" && m.fullscreen {
			label = "窗口模式"
		} else if item.id == "rdp-keys-toggle" && m.isAndroid() {
			label = "安卓按键"
		}
		page, _ := m.node("shell").Bounds()
		tipX := max(0, min(bounds.X-page.X+bounds.Width/2-95, page.Width-190))
		tipY := bounds.Y - page.Y + bounds.Height + 6
		if tipY+32 > page.Height {
			tipY = max(0, bounds.Y-page.Y-38)
		}
		m.floatingToolbar.tooltip = toolbarTooltip{text: m.tr(label), x: tipX, y: tipY}
		return
	}
}

func (m *Mod) hideToolbarTooltip() {
	m.floatingToolbar.tooltip = toolbarTooltip{}
}

func (m *Mod) syncToolbarTooltip(c *module.Context) error {
	bar := &m.floatingToolbar
	tip := bar.tooltip
	if tip == bar.renderedTooltip {
		return nil
	}
	node := m.node("rdp-tooltip")
	if tip.text != "" {
		node.SetText(tip.text)
		node.SetAttribute("style", fmt.Sprintf("left:%.2fpx;top:%.2fpx", tip.x, tip.y))
	}
	node.SetHidden(tip.text == "")
	// Apply tooltip layout before Onix processes CSS hover events. A pending
	// tooltip layout can otherwise leave the previous button's background painted.
	if err := c.Content().SyncHTML(); err != nil {
		return err
	}
	bar.renderedTooltip = tip
	return nil
}
