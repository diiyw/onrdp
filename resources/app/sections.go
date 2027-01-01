package app

import (
	"slices"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"
)

func (m *Mod) showPreferences(section string) {
	sections := []string{"connection", "appearance", "security", "relay", "mcp", "updates"}
	if m.page != "settings" || !slices.Contains(sections, section) || section == "updates" && m.updates.client == nil {
		return
	}
	for _, key := range sections {
		selectSource(m.node("pref:"+key), key == section)
		m.hide("pane-"+key, key != section)
	}
	m.dirty = true
}

// Keep one scroll container so that changing sections preserves the draft,
// keyboard focus order and the credential pickers' anchor coordinates.
func (m *Mod) goToSection(c *module.Context, section string) {
	if m.page != "edit" {
		return
	}
	targets := map[string]string{
		"basic":         "l10n-24",
		"devices":       "android-fields",
		"jump":          "ssh-jump",
		"credentials":   "editor-credentials",
		"authenticator": "ssh-authenticator",
		"network":       "rustdesk-network",
		"display":       "l10n-34",
		"video":         "android-video",
	}
	target, ok := targets[section]
	if !ok {
		return
	}
	for key := range targets {
		selectSource(m.node("section:"+key), key == section)
	}
	m.dirty = true
	viewport, _ := c.Content().HTMLNode(c.Content().Root(), "form-content")
	area, ok := viewport.ScrollContainer()
	if !ok {
		return
	}
	bounds, _ := m.node(target).Bounds()
	clip, _ := viewport.Bounds()
	scroll := c.Content().Mut[scene.UIScroll](area)
	if scroll != nil {
		offset := bounds.Y - clip.Y - 16
		if section == "basic" {
			offset = 0
		}
		scroll.Position[1] = -max(0, min(offset, scroll.ContentSize.Y()-scroll.ViewportSize.Y()))
	}
}

// A hidden pane may not have live controls until SyncHTML lays it out.
// Restore the current drafts when switching, including unsaved changes.
func (m *Mod) syncPreferenceFields(c *module.Context, section string) {
	switch section {
	case "connection":
		m.value(c, "setting-ssh-scrollback", m.sshScrollbackDraft)
	case "security":
		m.value(c, "setting-ssh-otp-prompts", m.sshOTPPromptsDraft)
	case "relay":
		m.value(c, "setting-relay-ip", m.relaySettings.ip)
		m.value(c, "setting-relay-port", m.relaySettings.port)
	case "mcp":
		m.value(c, "setting-mcp-ip", m.mcp.ip)
		m.value(c, "setting-mcp-port", m.mcp.port)
	}
}
