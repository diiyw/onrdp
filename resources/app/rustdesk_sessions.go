package app

import (
	"strconv"
	"strings"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
	"onrdp/internal/rustdesk/winsession"
)

type windowsSessionClient interface {
	WindowsSessions() *winsession.Prompt
	SelectWindowsSession(id uint64, sid string)
}

func (m *Mod) syncWindowsSessions(c *module.Context) {
	var pending *winsession.Prompt
	if m.page == "rdp" {
		if client, ok := m.client.(windowsSessionClient); ok {
			pending = client.WindowsSessions()
		}
	}
	if m.shownWindowsSessions != nil && m.shownWindowsSessions != pending {
		m.clearWindowsSessions()
	}
	if pending == nil {
		return
	}
	if m.confirm == "windows-session" {
		if state, ok := c.Content().Resource[*input.State](); ok && state.KeyPressed(input.KeyEscape) &&
			!state.KeyPressedDuringComposition(input.KeyEscape) {
			m.finishWindowsSession("")
		}
		return
	}
	if m.confirm != "" {
		return
	}

	m.shownWindowsSessions = pending
	m.requestConfirm("windows-session", "选择 Windows 会话", "请选择要连接的桌面。")
	m.hide("confirm-ok", true)
	list := m.node("confirm-windows-list")
	for _, session := range pending.Sessions {
		row := m.node("windows-session-template").Clone()
		row.SetAttribute("id", "confirm-windows:"+strconv.FormatUint(pending.ID, 10)+":"+session.SID)
		label, _ := row.FindByID("windows-session-name")
		label.RemoveAttribute("id")
		name := strings.Join(strings.Fields(session.Name), " ")
		if name == "" {
			name = m.tr("未命名会话")
		}
		label.SetText(name)
		number, _ := row.FindByID("windows-session-number")
		number.RemoveAttribute("id")
		number.SetText("ID " + session.SID)
		list.Append(row)
	}
	list.SetHidden(false)
	m.dirty = true
}

func (m *Mod) chooseWindowsSession(value string) {
	id, sid, ok := strings.Cut(value, ":")
	p := m.shownWindowsSessions
	if !ok || p == nil || id != strconv.FormatUint(p.ID, 10) {
		return
	}
	if _, found := p.Find(sid); found {
		m.finishWindowsSession(sid)
	}
}

func (m *Mod) finishWindowsSession(sid string) {
	p := m.shownWindowsSessions
	if m.confirm != "windows-session" || p == nil {
		return
	}
	if client, ok := m.client.(windowsSessionClient); ok && client.WindowsSessions() == p {
		client.SelectWindowsSession(p.ID, sid)
	}
	m.clearWindowsSessions()
}

func (m *Mod) clearWindowsSessions() {
	m.shownWindowsSessions = nil
	m.node("confirm-windows-list").Clear()
	m.hide("confirm-windows-list", true)
	m.hide("confirm-ok", false)
	if m.confirm == "windows-session" {
		m.confirm = ""
		m.hide("confirm-modal", true)
	}
	m.dirty = true
}
