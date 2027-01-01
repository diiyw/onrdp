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

	"onrdp/internal/rdpclient"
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
	m.libraryStates = make(map[string]rdpclient.State, len(m.tabs))
	for _, tab := range m.tabs {
		if m.page == "hosts" && tab.detached == nil {
			m.libraryStates[tab.selected] = tab.sessionStatus().State
			if tab.preview != "" && m.libraryStates[tab.selected] != rdpclient.StateConnected {
				m.library.frame.releasePreview(tab.preview)
				tab.preview = ""
			}
		}
	}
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
	m.libraryAddress = ""
	if count > 0 {
		protocol := protocolName(selected)
		address := selected.Endpoint()
		if selected.Protocol == store.Android || selected.Protocol == store.RustDesk {
			address = selected.Address
		}
		m.libraryAddress = address
		m.hide("copy-address", address == "" || m.host == nil || m.host.SetClipboardText == nil)
		method := protocol
		if selected.Protocol == store.Android {
			method = m.tr("设备序列号")
			if selected.Wireless {
				method = m.tr("无线调试")
			}
		}
		m.text("detail-method", method)
		m.hide("hero-monitor", selected.Protocol == store.Android || selected.Protocol == store.SSH)
		m.hide("hero-phone", selected.Protocol != store.Android)
		m.hide("hero-shell", selected.Protocol != store.SSH)
		state, open := m.libraryStates[selected.ID]
		m.text("detail-state", m.libraryStatus(state))
		m.class("detail-dot", dotClass(state))
		action := "连接主机"
		if open {
			action = "打开会话"
		}
		m.text("connect-label", m.tr(action))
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
	numGroups := len(groups)
	if _, ok := groups[""]; ok {
		numGroups--
	}
	if numGroups > 0 {
		m.treeHeading(list, "groups", m.tr("主机分组"), numGroups)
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
	if numGroups > 0 && len(groups[""]) > 0 {
		m.treeHeading(list, "ungrouped", m.tr("未分组"), len(groups[""]))
	}
	for _, h := range groups[""] {
		m.appendHostRow(list, h, selectedHostID)
	}
}

func (m *Mod) appendHostRow(list module.HTMLNode, h store.Host, selectedID string) {
	row := m.node("host-template").Clone()
	row.SetAttribute("id", "host-"+h.ID)
	setNode(row, "host-name", h.Name)
	if state := m.libraryStates[h.ID]; state == rdpclient.StateConnected || state == rdpclient.StateConnecting {
		dot, _ := row.FindByID("host-dot")
		dot.SetAttribute("class", dotClass(state))
		dot.SetHidden(false)
	}
	if h.Protocol == store.Android {
		setThemedIcon(row, "host-device", "device-mobile")
	} else if h.Protocol == store.SSH {
		for _, id := range []string{"host-device", "host-device-dark"} {
			icon, _ := row.FindByID(id)
			icon.SetAttribute("src", "icons/terminal.svg")
		}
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

var badgeColors = []string{"#315ccc", "#6550ad", "#4465aa", "#484db4", "#376292", "#80549a", "#53628c", "#574d9d"}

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
	sessions := m.node("session-list")
	sessions.Clear()
	hasSessions := false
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
		if m.page == "hosts" {
			m.appendSession(sessions, tab, h)
			hasSessions = true
		}
	}
	m.hide("sessions", !hasSessions)
}

func protocolName(h store.Host) string {
	switch h.Protocol {
	case store.Android:
		return "Android"
	case store.RustDesk:
		return "RustDesk"
	case "":
		return "RDP"
	default:
		return strings.ToUpper(h.Protocol)
	}
}

func (m *Mod) treeHeading(list module.HTMLNode, id, label string, count int) {
	row := m.node("tree-heading-template").Clone()
	row.SetAttribute("id", "heading-"+id)
	setNode(row, "tree-label", label)
	setNode(row, "tree-count", strconv.Itoa(count))
	list.Append(row)
}

func dotClass(state rdpclient.State) string {
	switch state {
	case rdpclient.StateConnected:
		return "status-dot live"
	case rdpclient.StateConnecting:
		return "status-dot pending"
	default:
		return "status-dot"
	}
}

func (m *Mod) libraryStatus(state rdpclient.State) string {
	if state == rdpclient.StateClosed {
		return m.tr("已断开")
	}
	return m.statusText(rdpclient.Snapshot{State: state})
}

func (m *Mod) appendSession(list module.HTMLNode, tab *connectionTab, h store.Host) {
	row := m.node("session-template").Clone()
	row.SetAttribute("id", "session:"+h.ID)
	state := m.libraryStates[tab.selected]
	row.SetAttribute("title", h.Name+" · "+m.libraryStatus(state))
	setNode(row, "session-name", h.Name)
	setNode(row, "session-protocol", protocolName(h))
	dot, _ := row.FindByID("session-dot")
	dot.SetAttribute("class", dotClass(state))
	preview, _ := row.FindByID("session-preview")
	switch {
	case tab.preview != "":
		preview.SetAttribute("src", tab.preview)
	case h.Protocol == store.SSH:
		preview.SetAttribute("src", "icons/hero-shell.svg")
	case h.Protocol == store.Android:
		preview.SetAttribute("src", "icons/hero-phone.svg")
	}
	list.Append(row)
}
