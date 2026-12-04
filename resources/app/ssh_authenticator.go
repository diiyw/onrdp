package app

import (
	"errors"
	"strings"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/window"
	"github.com/onix-engine/onix/window/filedialog"

	"onrdp/internal/authenticator"
	"onrdp/internal/i18n"
	"onrdp/internal/store"
)

func (m *Mod) renderSSHAuthenticator() {
	bound := m.draft.SSHAuthenticator != ""
	hasDraft := m.sshAuthenticatorDraft != nil || strings.TrimSpace(m.fields["ssh-authenticator"]) != ""
	m.hide("ssh-authenticator-saved", !bound || hasDraft)
	m.hide("ssh-authenticator-pending", !hasDraft)
	placeholder := "otpauth-migration://offline?data=…"
	if bound {
		placeholder = m.tr("留空保留现有验证器")
	}
	m.node("field-ssh-authenticator").SetAttribute("placeholder", placeholder)
	m.hide("ssh-authenticator-remove", !bound && !hasDraft)
	m.hide("ssh-authenticator-options", !bound && !hasDraft)
	m.toggle("ssh-authenticator-autofill", m.draft.SSHAutoFill && (bound || hasDraft))
	m.toggle("ssh-authenticator-autosubmit", m.draft.SSHAutoSubmit && (bound || hasDraft))
}

func (m *Mod) chooseSSHAuthenticatorImage(c *module.Context) {
	filedialog.Register()
	options := window.FileDialogOptions{
		Title:   m.tr("导入验证器二维码"),
		Filters: []window.FileDialogFilter{{Name: "PNG / JPEG", Extensions: []string{"png", "jpg", "jpeg"}}},
	}
	var path string
	var err error
	if m.host != nil && m.host.Context != nil {
		path, err = m.host.Context.OpenFile(options)
	} else {
		path, err = window.OpenFile(options)
	}
	if err != nil {
		m.toast(i18n.NewError("无法打开图片选择器，可将二维码图片拖到表单"))
	} else if path != "" {
		m.importSSHAuthenticatorImage(c, path)
	}
}

func (m *Mod) importSSHAuthenticatorImage(c *module.Context, path string) {
	token, err := authenticator.ReadQR(path)
	if err != nil {
		m.toast(sshAuthenticatorImportError(err))
		return
	}
	m.clearSSHAuthenticatorDraft(c)
	m.sshAuthenticatorDraft = &token
	m.renderSSHAuthenticator()
	m.dirty = true
}

func (m *Mod) clearSSHAuthenticatorDraft(c *module.Context) {
	if m.sshAuthenticatorDraft != nil {
		clear(m.sshAuthenticatorDraft.Secret)
		m.sshAuthenticatorDraft = nil
	}
	m.fields["ssh-authenticator"] = ""
	m.value(c, "field-ssh-authenticator", "")
}

func (m *Mod) saveSSHHost(h store.Host) error {
	h.SSHAuthenticator, h.SSHAutoFill = m.draft.SSHAuthenticator, m.draft.SSHAutoFill
	h.SSHAutoSubmit = m.draft.SSHAutoSubmit
	token := m.sshAuthenticatorDraft
	if link := strings.TrimSpace(m.fields["ssh-authenticator"]); link != "" {
		parsed, err := authenticator.Parse(link)
		if err != nil {
			return sshAuthenticatorImportError(err)
		}
		defer clear(parsed.Secret)
		token = &parsed
	}
	return m.vault.SaveHostWithSSHAuthenticator(h, token)
}

func sshAuthenticatorImportError(err error) error {
	if errors.Is(err, authenticator.ErrAccountCount) {
		return i18n.NewError("请在手机上仅导出这台 SSH 主机对应的一个验证码账号")
	}
	return i18n.NewError("无法读取 TOTP 验证器链接或二维码")
}

func (m *Mod) clickSSHAuthenticator(c *module.Context, id string) {
	if m.page != "edit" || m.draft.Protocol != store.SSH {
		return
	}
	switch id {
	case "ssh-authenticator-import":
		m.chooseSSHAuthenticatorImage(c)
	case "ssh-authenticator-remove":
		m.draft.SSHAuthenticator = ""
		m.draft.SSHAutoFill = false
		m.draft.SSHAutoSubmit = false
		m.clearSSHAuthenticatorDraft(c)
	case "ssh-authenticator-autofill", "ssh-authenticator-autosubmit":
		if m.draft.SSHAuthenticator != "" || m.sshAuthenticatorDraft != nil ||
			strings.TrimSpace(m.fields["ssh-authenticator"]) != "" {
			if id == "ssh-authenticator-autosubmit" {
				m.draft.SSHAutoSubmit = !m.draft.SSHAutoSubmit
			} else {
				m.draft.SSHAutoFill = !m.draft.SSHAutoFill
			}
		}
	}
	m.renderSSHAuthenticator()
	m.dirty = true
}
