package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
)

type pickerHost struct{ id, name string }

type hostPicker struct {
	groups map[string][]pickerHost
	group  string
}

func (m *Mod) openHostPicker() {
	m.releaseDesktopInput()
	groups := make(map[string][]pickerHost)
	hosts := m.vault.Snapshot().Hosts
	for _, host := range hosts {
		groups[host.Group] = append(groups[host.Group], pickerHost{host.ID, host.Name})
	}
	for _, members := range groups {
		slices.SortStableFunc(members, func(a, b pickerHost) int {
			return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
		})
	}
	m.picker = &hostPicker{groups: groups}
	items := m.node("picker-items")
	items.Clear()
	for _, group := range slices.Sorted(maps.Keys(groups)) {
		if group != "" {
			row := m.pickerItem("pick-group:"+group, group)
			row.SetAttribute("aria-haspopup", "menu")
			row.SetAttribute("aria-expanded", "false")
			row.SetAttribute("aria-controls", "picker-submenu")
			items.Append(row)
		}
	}
	m.appendPickerHosts(items, groups[""])
	anchor, _ := m.node("new-tab").Bounds()
	bar, _ := m.node("titlebar").Bounds()
	// Leave space for the submenu when the tab strip pushes the picker to the right.
	columnWidth := min(float32(184), bar.Width/2-2)
	menuWidth := columnWidth
	if len(groups) > 1 || (len(groups) == 1 && len(groups[""]) == 0) {
		menuWidth += columnWidth
	}
	left := max(0, min(anchor.X-bar.X, bar.Width-menuWidth-4))
	m.node("picker-menus").SetAttribute("style", fmt.Sprintf("left:%.2fpx", left))
	m.node("new-tab").SetAttribute("aria-expanded", "true")
	m.hide("picker-empty", len(hosts) != 0)
	m.hide("picker-submenu", true)
	m.hide("host-picker", false)
	m.hideToolbarTooltip()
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
		list.Append(m.pickerItem("pick-host:"+host.id, host.name))
	}
}

func (m *Mod) pickerPointer(c *module.Context, event module.Input) {
	switch event.Event.Kind {
	case scene.InputEventPress:
		drag, _ := m.node("title-drag").Bounds()
		if containsPoint(drag, event.Event.X, event.Event.Y) {
			m.closeHostPicker()
		}
	case scene.InputEventEnter, scene.InputEventMove:
		if group, ok := strings.CutPrefix(event.HTMLID, "pick-group:"); ok {
			m.showPickerGroup(c, group)
		} else if m.picker.group != "" && strings.HasPrefix(event.HTMLID, "pick-host:") {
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
	// Align the submenu to its group, keeping the last item inside the window.
	item, _ := row.Bounds()
	area, _ := m.node("host-picker").Bounds()
	top := item.Y - area.Y - 5
	content := c.Content()
	menu, _ := content.HTMLNode(content.Root(), "picker-menu")
	if container, ok := menu.ScrollContainer(); ok {
		if scroll, ok := content.Get[scene.UIScroll](container); ok {
			top += scroll.Position[1]
		}
	}
	top = max(0, min(top, area.Height-float32(len(members)*28+10)-4))
	submenu.SetAttribute("style", fmt.Sprintf("margin-top:%.2fpx", top))
}

func (m *Mod) closeHostPicker() {
	if m.picker == nil {
		return
	}
	m.picker = nil
	m.hide("host-picker", true)
	m.node("new-tab").SetAttribute("aria-expanded", "false")
}
