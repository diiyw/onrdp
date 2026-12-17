package app

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/module"
	"github.com/rivo/uniseg"

	"onrdp/internal/store"
)

func (m *Mod) renderLists() {
	if m.vault == nil {
		return
	}
	book := m.libraryBook()
	hosts := book.Hosts
	m.listDirty = false
	slices.SortStableFunc(hosts, func(a, b store.Host) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	query := strings.ToLower(m.query)
	groups := make(map[string][]store.Host)
	for _, name := range book.Groups {
		if strings.Contains(strings.ToLower(name), query) {
			groups[name] = nil
		}
	}
	var first, selected store.Host
	count := 0
	for _, h := range hosts {
		if !strings.Contains(strings.ToLower(h.Name+" "+h.Address+" "+h.Group), query) {
			continue
		}
		groups[h.Group] = append(groups[h.Group], h)
		count++
		if first.ID == "" {
			first = h
		}
		if h.ID == m.libraryHost {
			selected = h
		}
	}
	if selected.ID == "" {
		selected = first
	}
	m.libraryHost = selected.ID
	m.renderHostTree(groups, selected)

	m.text("host-count", m.tr("%d 台主机", count))
	m.hide("host-details", count == 0)
	m.hide("hosts-empty", count > 0)
	relayed := m.relayBrowser.visible
	m.hide("sidebar-add", relayed)
	m.hide("detail-edit", relayed)
	m.hide("detail-copy", relayed)
	m.hide("detail-delete", relayed)
	m.hide("empty-add", relayed || len(hosts) > 0)
	m.hide("host-relay-source", !relayed || m.relayBrowser.connection == nil)
	if relayed && m.relayBrowser.connection != nil {
		m.text("host-relay-source", m.tr("经由 %s", m.relayBrowser.connection.peer.Address))
	}
	if count > 0 {
		protocol := strings.ToUpper(selected.Protocol)
		address := selected.Endpoint()
		switch selected.Protocol {
		case store.Android:
			protocol, address = "Android", selected.Address
		case store.RustDesk:
			protocol, address = "RustDesk", selected.Address
		case "":
			protocol = "RDP"
		}
		m.text("detail-name", selected.Name)
		m.text("detail-protocol", protocol)
		m.text("detail-address", address)
		m.text("detail-user", selected.User)
		m.hide("detail-user-row", selected.User == "")
		group := selected.Group
		if group == "" {
			group = m.tr("未分组")
		}
		m.text("detail-group", group)
		w, h := selected.Resolution()
		m.text("detail-display", fmt.Sprintf("%d × %d", w, h))
		m.hide("detail-display-row", protocol != "RDP")
	} else if len(hosts) > 0 {
		m.text("empty-title", m.tr("没有找到主机"))
		m.text("empty-description", m.tr("试试其他关键词，或清空搜索框。"))
	} else if relayed {
		m.text("empty-title", m.tr("中转服务没有主机"))
		m.text("empty-description", "")
	} else {
		m.text("empty-title", m.tr("尚未添加主机"))
		m.text("empty-description", m.tr("添加一台主机，即可从列表打开连接。"))
	}
	if relayed {
		m.renderTabs(m.vault.Snapshot().Hosts)
	} else {
		m.renderTabs(hosts)
	}
}

func (m *Mod) toggleHostGroupPicker(c *module.Context) {
	if m.page != "edit" {
		return
	}
	if m.hostGroupPickerOpen {
		m.setHostGroupPicker(false)
		return
	}
	book := m.vault.Snapshot()
	groups := make(map[string]struct{}, len(book.Groups))
	for _, name := range book.Groups {
		groups[name] = struct{}{}
	}
	for _, host := range book.Hosts {
		groups[host.Group] = struct{}{}
	}
	delete(groups, "")
	if len(groups) == 0 {
		return
	}

	list := m.node("host-group-choices")
	list.Clear()
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		m.appendFormPickerChoice(list, "host-group-option:"+name, name)
	}
	m.setHostGroupPicker(true)
	if err := c.Content().SyncHTML(); err != nil {
		m.toast(err)
	}
}

func (m *Mod) setHostGroupPicker(open bool) {
	if m.hostGroupPickerOpen == open {
		return
	}
	m.hostGroupPickerOpen = open
	m.node("host-group-choose").SetAttribute("aria-expanded", strconv.FormatBool(open))
	m.hide("host-group-picker", !open)
	m.dirty = true
}

func (m *Mod) chooseHostGroup(c *module.Context, group string) {
	if !m.hostGroupPickerOpen {
		return
	}
	m.fields["group"] = group
	m.value(c, "field-group", group)
	m.setHostGroupPicker(false)
	if err := c.Content().SyncHTML(); err != nil {
		m.toast(err)
	}
	if field, ok := c.Content().HTMLControl(c.Content().Root(), "field-group"); ok {
		c.Content().Focus(field)
	}
}

func (m *Mod) appendFormPickerChoice(list module.HTMLNode, id, label string) {
	button := m.node("form-picker-option-template").Clone()
	button.SetAttribute("id", id)
	button.SetText(label)
	list.Append(button)
}

func (m *Mod) renderHostTree(groups map[string][]store.Host, selected store.Host) {
	m.cancelHostDrag()
	list := m.node("host-list")
	list.Clear()
	m.groupRows = make(map[string]module.HTMLNode, len(groups))
	if m.groupEdit != nil && m.groupEdit.name == "" {
		list.Append(m.groupEditorRow())
	}
	activeGroup := m.libraryGroup
	if _, visible := groups[activeGroup]; !visible {
		activeGroup = ""
	}
	if activeGroup == "" && selected.Group != "" && !m.hostGroupExpanded(selected.Group) {
		activeGroup = selected.Group
	}
	selectedHostID := selected.ID
	if activeGroup != "" {
		selectedHostID = ""
	}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		if name == "" {
			continue
		}
		hosts := groups[name]
		expanded := m.hostGroupExpanded(name)
		branch := m.node("group-template").Clone()
		branch.SetAttribute("id", "group-branch:"+name)
		header, _ := branch.FindByID("group-header")
		if !m.relayBrowser.visible {
			header.SetAttribute("data-editable", "")
		}
		button, _ := branch.FindByID("group-toggle")
		button.SetAttribute("id", "group:"+name)
		button.SetAttribute("title", name)
		button.SetAttribute("aria-expanded", strconv.FormatBool(expanded))
		button.SetAttribute("aria-controls", "group-hosts:"+name)
		setNode(button, "group-name", name)
		setNode(button, "group-count", strconv.Itoa(len(hosts)))
		rename, _ := branch.FindByID("group-rename")
		rename.SetAttribute("id", "rename-group:"+name)
		rename.SetAttribute("title", m.tr("重命名分组"))
		rename.SetAttribute("aria-label", m.tr("重命名分组"))
		rename.SetHidden(m.relayBrowser.visible)
		if m.groupEdit != nil && m.groupEdit.name == name {
			header.RemoveAttribute("class")
			header.Clear()
			header.Append(m.groupEditorRow())
		} else if activeGroup == name {
			header.SetAttribute("class", "nav-item group-header selected")
			button.SetAttribute("aria-current", "true")
		}
		children, _ := branch.FindByID("group-hosts")
		children.SetAttribute("id", "group-hosts:"+name)
		children.SetAttribute("aria-labelledby", "group:"+name)
		children.SetHidden(!expanded)
		if expanded {
			for _, h := range hosts {
				m.appendHostRow(children, h, selectedHostID)
			}
		}
		list.Append(branch)
		m.groupRows[name] = branch
	}
	for _, h := range groups[""] {
		m.appendHostRow(list, h, selectedHostID)
	}
}

func (m *Mod) appendHostRow(list module.HTMLNode, h store.Host, selectedID string) {
	row := m.node("host-template").Clone()
	row.SetAttribute("id", "host-"+h.ID)
	setNode(row, "host-name", h.Name)
	if h.Protocol == store.Android {
		setThemedIcon(row, "host-device", "device-mobile")
	}
	button, _ := row.FindByID("host-connect")
	button.SetAttribute("id", "connect:"+h.ID)
	button.SetAttribute("title", h.Name)
	if h.ID == selectedID {
		button.SetAttribute("class", "nav-item selected")
		button.SetAttribute("aria-current", "true")
	}
	list.Append(row)
}

func (m *Mod) selectLibraryHost(id string) {
	m.libraryHost = id
	m.libraryGroup = ""
}

func (m *Mod) revealLibraryHost(id, group string) {
	m.selectLibraryHost(id)
	if group != "" {
		m.expandedGroups[group] = true
		delete(m.collapsedSearchGroups, group)
	}
}

func (m *Mod) hostGroupExpanded(name string) bool {
	if m.query != "" {
		return !m.collapsedSearchGroups[name]
	}
	return m.expandedGroups[name]
}

func (m *Mod) toggleHostGroup(name string) {
	m.libraryGroup = name
	overrides := m.expandedGroups
	if m.query != "" {
		if m.collapsedSearchGroups == nil {
			m.collapsedSearchGroups = make(map[string]bool)
		}
		overrides = m.collapsedSearchGroups
	}
	if overrides[name] {
		delete(overrides, name)
	} else {
		overrides[name] = true
	}
	m.listDirty = true
	m.dirty = true
}

var badgeColors = []string{"#365fa4", "#8050a0", "#267467", "#995036", "#506e31", "#985070", "#416e87", "#775e2a"}

func (m *Mod) nextBadgeColor() string {
	available := make([]string, 0, len(badgeColors))
	for _, color := range badgeColors {
		if !slices.ContainsFunc(m.tabs, func(tab *connectionTab) bool { return tab.badgeColor == color }) {
			available = append(available, color)
		}
	}
	if len(available) == 0 {
		available = badgeColors
	}
	return available[rand.IntN(len(available))]
}

func (m *Mod) renderTabs(hosts []store.Host) {
	tabs := m.node("tab-list")
	tabs.Clear()
	for _, tab := range m.tabs {
		if tab.detached != nil {
			continue
		}
		var h store.Host
		if tab.relayHost != nil {
			h = tab.relayHost.host
		} else {
			index := slices.IndexFunc(hosts, func(h store.Host) bool { return h.ID == tab.selected })
			if index < 0 {
				continue
			}
			h = hosts[index]
		}
		android := tab.androidTabs()
		active := m.page == "rdp" && m.connectionTab == tab && (android == nil || android.display == 0)
		row := m.node("tab-template").Clone()
		row.SetAttribute("id", "tab-item:"+h.ID)
		row.SetAttribute("data-active", strconv.FormatBool(active))
		button, _ := row.FindByID("tab-name")
		button.SetAttribute("id", "tab:"+h.ID)
		button.SetAttribute("title", h.Name)
		button.SetAttribute("aria-selected", strconv.FormatBool(active))
		button.SetAttribute("aria-label", h.Name)
		setNode(row, "tab-label", h.Name)
		initial, _, _, _ := uniseg.FirstGraphemeClusterInString(strings.TrimSpace(h.Name), -1)
		badge, _ := row.FindByID("tab-initial")
		badge.SetText(strings.ToUpper(initial))
		badge.SetAttribute("style", "background-color:"+tab.badgeColor)
		closeButton, _ := row.FindByID("tab-close")
		closeButton.SetAttribute("id", "close:"+h.ID)
		closeButton.SetAttribute("aria-label", m.tr("关闭标签页")+" · "+h.Name)
		tabs.Append(row)
	}
}
