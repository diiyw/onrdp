package app

import (
	"strconv"
	"strings"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
)

type groupEditor struct {
	name, value string
	focus       bool
}

func (m *Mod) setSidebarAddMenu(open bool) {
	if m.sidebarAddOpen == open {
		return
	}
	m.sidebarAddOpen = open
	m.node("sidebar-add").SetAttribute("aria-expanded", strconv.FormatBool(open))
	m.hide("sidebar-add-menu", !open)
	m.dirty = true
}

func (m *Mod) beginGroupEdit(c *module.Context, name string) {
	if m.page == "edit" {
		m.clearSecrets(c)
	}
	if m.page != "hosts" {
		m.route("hosts")
	}
	m.groupEdit = &groupEditor{name: name, value: name, focus: true}
	m.listDirty, m.dirty = true, true
}

func (m *Mod) cancelGroupEdit() {
	if m.groupEdit != nil {
		m.groupEdit = nil
		m.listDirty, m.dirty = true, true
	}
}

func (m *Mod) groupEditorRow() module.HTMLNode {
	return m.nameEditorRow("group", "分组名称", m.groupEdit.value, true)
}

func (m *Mod) nameEditorRow(prefix, label, value string, folder bool) module.HTMLNode {
	row := m.node("name-edit-template").Clone()
	row.SetAttribute("id", prefix+"-edit")
	icon, _ := row.FindByID("name-folder-template")
	icon.SetAttribute("id", prefix+"-folder")
	icon.SetHidden(!folder)
	field, _ := row.FindByID("name-input-template")
	field.SetAttribute("id", prefix+"-name-input")
	field.SetAttribute("aria-label", m.tr(label))
	field.SetAttribute("placeholder", m.tr(label))
	field.SetAttribute("value", value)
	for _, action := range []struct{ template, id, key string }{
		{"name-save-template", prefix + "-save", "保存"},
		{"name-cancel-template", prefix + "-cancel", "取消"},
	} {
		button, _ := row.FindByID(action.template)
		button.SetAttribute("id", action.id)
		button.SetAttribute("title", m.tr(action.key))
		button.SetAttribute("aria-label", m.tr(action.key))
	}
	return row
}

func (m *Mod) focusGroupEditor(c *module.Context) {
	if m.groupEdit == nil || !m.groupEdit.focus {
		return
	}
	content := c.Content()
	field, ok := content.HTMLControl(content.Root(), "group-name-input")
	if !ok || !content.Focus(field) {
		return
	}
	m.groupEdit.focus = false
	revealEditorRow(c, "library-scroll", "group-edit")
}

func revealEditorRow(c *module.Context, viewportID, rowID string) {
	content := c.Content()
	viewport, _ := content.HTMLNode(content.Root(), viewportID)
	area, ok := viewport.ScrollContainer()
	if !ok {
		return
	}
	row, _ := content.HTMLNode(content.Root(), rowID)
	bounds, _ := row.Bounds()
	clip, _ := viewport.Bounds()
	scroll := content.Mut[scene.UIScroll](area)
	if scroll != nil {
		top := bounds.Y - clip.Y
		offset := max(top+bounds.Height-clip.Height, min(-scroll.Position[1], top))
		scroll.Position[1] = -max(0, min(offset, scroll.ContentSize.Y()-scroll.ViewportSize.Y()))
	}
}

func (m *Mod) saveGroup(c *module.Context) {
	if m.groupEdit == nil {
		return
	}
	previous := m.groupEdit.name
	name := strings.TrimSpace(m.groupEdit.value)
	if err := m.vault.SaveGroup(previous, name); err != nil {
		m.toast(err)
		m.groupEdit.focus = true
		m.dirty = true
		return
	}
	if previous != "" && previous != name {
		if m.libraryGroup == previous {
			m.libraryGroup = name
		}
		for _, overrides := range []map[string]bool{m.expandedGroups, m.collapsedSearchGroups} {
			if overrides[previous] {
				overrides[name] = true
				delete(overrides, previous)
			}
		}
	}
	if m.query != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(m.query)) {
		m.input("search", "")
		m.value(c, "search", "")
	}
	m.cancelGroupEdit()
}
