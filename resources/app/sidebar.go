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
	row := m.node("group-edit-template").Clone()
	row.SetAttribute("id", "group-edit")
	field, _ := row.FindByID("group-name-template")
	field.SetAttribute("id", "group-name-input")
	field.SetAttribute("aria-label", m.tr("分组名称"))
	field.SetAttribute("placeholder", m.tr("分组名称"))
	field.SetAttribute("value", m.groupEdit.value)
	for _, action := range []struct{ template, id, key string }{
		{"group-save-template", "group-save", "保存"},
		{"group-cancel-template", "group-cancel", "取消"},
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
	viewport, _ := content.HTMLNode(content.Root(), "library-scroll")
	area, ok := viewport.ScrollContainer()
	if !ok {
		return
	}
	row, _ := m.root.FindByID("group-edit")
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
		for _, collapsed := range []map[string]bool{m.collapsedGroups, m.collapsedSearchGroups} {
			if collapsed[previous] {
				collapsed[name] = true
				delete(collapsed, previous)
			}
		}
	}
	if m.query != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(m.query)) {
		m.input("search", "")
		m.value(c, "search", "")
	}
	m.cancelGroupEdit()
}
