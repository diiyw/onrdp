package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"

	"onrdp/internal/store"
)

type pickerHost struct{ id, name string }

type hostPicker struct {
	trigger string
	groups  map[string][]pickerHost
	group   string
}

func (m *Mod) openHostPicker(trigger string, at popupPoint) {
	m.closeHostPicker()
	if trigger == "jump-choose" && (m.page != "edit" || !m.jumpEnabled || !m.draft.SupportsSSHJump()) {
		return
	}
	m.releaseDesktopInput()
	groups := make(map[string][]pickerHost)
	emptyLabel := "尚未添加主机"
	hosts := m.libraryBook().Hosts
	if trigger == "jump-choose" {
		emptyLabel = "没有可选的 SSH 主机"
	}
	for _, host := range hosts {
		item := pickerHost{"pick-host:" + host.ID, host.Name}
		if trigger == "jump-choose" {
			if host.Protocol != store.SSH || host.ID == m.draft.ID {
				continue
			}
			item = pickerHost{"pick-jump:" + host.ID, sshHostLabel(host)}
		}
		groups[host.Group] = append(groups[host.Group], item)
	}
	for _, members := range groups {
		slices.SortStableFunc(members, func(a, b pickerHost) int {
			return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
		})
	}
	m.picker = &hostPicker{trigger: trigger, groups: groups}
	items := m.node("picker-items")
	items.Clear()
	rows := len(groups[""])
	for _, group := range slices.Sorted(maps.Keys(groups)) {
		if group != "" {
			row := m.pickerItem("pick-group:"+group, group)
			row.SetAttribute("aria-haspopup", "menu")
			row.SetAttribute("aria-expanded", "false")
			row.SetAttribute("aria-controls", "picker-submenu")
			items.Append(row)
			rows++
		}
	}
	m.appendPickerHosts(items, groups[""])
	shell, _ := m.node("shell").Bounds()
	width := min(float32(184), shell.Width/2-2)
	height := min(menuHeight(max(rows, 1)), shell.Height-44)
	m.placePopup("picker-menus", at, width, height)
	m.node("picker-menu").SetAttribute("aria-labelledby", trigger)
	m.node(trigger).SetAttribute("aria-expanded", "true")
	m.text("picker-empty", m.tr(emptyLabel))
	m.hide("picker-empty", rows != 0)
	m.hide("picker-submenu", true)
	m.hide("host-picker", false)
	m.hideToolbarTooltip()
	m.dirty = true
}

func (m *Mod) pickerItem(id, label string) module.HTMLNode {
	row := m.node("picker-item-template").Clone()
	row.SetAttribute("id", id)
	row.SetAttribute("title", label)
	setNode(row, "picker-label", label)
	return row
}

func (m *Mod) appendPickerHosts(list module.HTMLNode, hosts []pickerHost) {
	for _, host := range hosts {
		list.Append(m.pickerItem(host.id, host.name))
	}
}

func (m *Mod) pickerPointer(c *module.Context, event module.Input) {
	switch event.Event.Kind {
	case scene.InputEventPress:
		drag, _ := m.node("title-drag").Bounds()
		menu, _ := m.node("picker-menu").Bounds()
		submenu, _ := m.node("picker-submenu").Bounds()
		x, y := event.Event.X, event.Event.Y
		if containsPoint(drag, x, y) && !containsPoint(menu, x, y) && !containsPoint(submenu, x, y) {
			m.closeHostPicker()
		}
	case scene.InputEventEnter, scene.InputEventMove:
		if group, ok := strings.CutPrefix(event.HTMLID, "pick-group:"); ok {
			m.showPickerGroup(c, group)
		} else if m.picker.group != "" && (strings.HasPrefix(event.HTMLID, "pick-host:") || strings.HasPrefix(event.HTMLID, "pick-jump:")) {
			if _, ok := m.node("picker-items").FindByID(event.HTMLID); ok {
				m.showPickerGroup(c, "")
			}
		}
	}
}

func (m *Mod) showPickerGroup(c *module.Context, group string) {
	if m.picker == nil || m.picker.group == group {
		return
	}
	list := m.node("picker-items")
	if previous, ok := list.FindByID("pick-group:" + m.picker.group); ok {
		previous.SetAttribute("aria-expanded", "false")
	}
	m.picker.group = group
	submenu := m.node("picker-submenu")
	submenu.SetHidden(group == "")
	if group == "" {
		return
	}
	id := "pick-group:" + group
	row, _ := list.FindByID(id)
	row.SetAttribute("aria-expanded", "true")
	submenu.SetAttribute("aria-labelledby", id)
	submenu.Clear()
	members := m.picker.groups[group]
	m.appendPickerHosts(submenu, members)
	// Align the submenu to its group and choose the side with room for it.
	item, _ := row.Bounds()
	mainMenu, _ := m.node("picker-menu").Bounds()
	viewport := m.popupViewport()
	shell, _ := m.node("shell").Bounds()
	height := min(menuHeight(len(members)), shell.Height-44)
	y := item.Y - 5
	content := c.Content()
	menu, _ := content.HTMLNode(content.Root(), "picker-menu")
	if container, ok := menu.ScrollContainer(); ok {
		if scroll, ok := content.Get[scene.UIScroll](container); ok {
			y += scroll.Position[1]
		}
	}
	top := max(viewport.Y, min(y, viewport.Y+viewport.Height-height)) - mainMenu.Y
	spaceLeft := mainMenu.X - viewport.X
	spaceRight := viewport.X + viewport.Width - mainMenu.X - mainMenu.Width
	left, width := mainMenu.Width, min(mainMenu.Width, spaceRight)
	if spaceRight < mainMenu.Width && spaceLeft > spaceRight {
		width = min(mainMenu.Width, spaceLeft)
		left = -width
	}
	submenu.SetAttribute("style", fmt.Sprintf("left:%.2fpx;top:%.2fpx;width:%.2fpx", left, top, width))
}

func (m *Mod) closeHostPicker() {
	if m.picker == nil {
		return
	}
	m.node(m.picker.trigger).SetAttribute("aria-expanded", "false")
	m.picker = nil
	m.hide("host-picker", true)
	m.dirty = true
}
