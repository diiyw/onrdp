package app

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"

	"github.com/rivo/uniseg"

	"onrdp/internal/store"
)

func (m *Mod) renderLists() {
	if m.vault == nil {
		return
	}
	hosts := m.vault.Snapshot().Hosts
	m.listDirty = false
	m.renderSources(hosts)
	slices.SortStableFunc(hosts, func(a, b store.Host) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	list := m.node("host-list")
	list.Clear()
	query := strings.ToLower(m.query)
	var first, selected store.Host
	count := 0
	for _, h := range hosts {
		if (m.groupFilter != "" && h.Group != m.groupFilter) || !strings.Contains(strings.ToLower(h.Name+" "+h.Address+" "+h.Group), query) {
			continue
		}
		count++
		if first.ID == "" {
			first = h
		}
		if h.ID == m.libraryHost {
			selected = h
		}
		row := m.node("host-template").Clone()
		row.SetAttribute("id", "host-"+h.ID)
		setNode(row, "host-name", h.Name)
		if h.Protocol == store.Android {
			setThemedIcon(row, "host-device", "device-mobile")
		}
		button, _ := row.FindByID("host-connect")
		button.SetAttribute("id", "connect:"+h.ID)
		button.SetAttribute("title", h.Name)
		list.Append(row)
	}
	if selected.ID == "" {
		selected = first
	}
	m.libraryHost = selected.ID

	if row, ok := list.FindByID("connect:" + selected.ID); ok {
		row.SetAttribute("class", "nav-item selected")
		row.SetAttribute("aria-current", "true")
	}
	m.text("host-count", m.tr("%d 台主机", count))
	m.hide("host-details", count == 0)
	m.hide("hosts-empty", count > 0)
	m.hide("empty-add", len(hosts) > 0)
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
		m.text("empty-description", m.tr("试试其他关键词，或切换到全部主机。"))
	} else {
		m.text("empty-title", m.tr("尚未添加主机"))
		m.text("empty-description", m.tr("添加一台主机，即可从列表打开连接。"))
	}
	m.renderTabs(hosts)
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
		index := slices.IndexFunc(hosts, func(h store.Host) bool { return h.ID == tab.selected })
		if index < 0 {
			continue
		}
		h := hosts[index]
		row := m.node("tab-template").Clone()
		row.SetAttribute("id", "tab-item:"+h.ID)
		row.SetAttribute("data-active", strconv.FormatBool(m.page == "rdp" && m.connectionTab == tab))
		button, _ := row.FindByID("tab-name")
		button.SetAttribute("id", "tab:"+h.ID)
		button.SetAttribute("title", h.Name)
		button.SetAttribute("aria-selected", strconv.FormatBool(m.page == "rdp" && m.connectionTab == tab))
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
