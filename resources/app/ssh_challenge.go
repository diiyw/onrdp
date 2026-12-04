package app

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"

	"onrdp/internal/i18n"
	"onrdp/internal/store"
)

type sshChallenge struct {
	name, instruction string
	prompts           []string
	echoes            []bool
	replies           chan []string
	codeError         error
}

func (s *sshTerminal) requestChallenge(ctx context.Context, name, instruction string, prompts []string, echoes []bool, customPrompts string) ([]string, error) {
	if len(prompts) == 0 {
		return nil, nil
	}
	if len(prompts) > 16 || len(prompts) != len(echoes) {
		return nil, i18n.NewError("SSH 服务器发来的验证请求无效")
	}
	request := &sshChallenge{name: name, instruction: instruction, prompts: prompts, echoes: echoes}
	if s.autoSubmit && s.authenticatorRef != "" && len(prompts) == 1 && isSSHOTP(prompts[0], customPrompts) {
		// If the server asks again, let the user respond instead of resending the code.
		s.autoSubmit = false
		code, _, err := sshAuthCode(s.authenticatorRef)
		if err == nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return []string{code}, nil
		}
		request.codeError = err
	}
	request.replies = make(chan []string, 1)
	if !s.post(sshEvent{challenge: request}) {
		return nil, ctx.Err()
	}
	select {
	case answers := <-request.replies:
		if answers == nil {
			return nil, i18n.NewError("已取消 SSH 验证")
		}
		return answers, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type sshAuthDialog struct {
	session   *sshTerminal
	challenge *sshChallenge
	answers   []string
	otpIndex  int
	focus     bool
	expires   time.Time
}

func sshAnswerID(index int) string {
	return "confirm-ssh-answer-" + strconv.Itoa(index)
}

func (m *Mod) syncSSHAuthDialog(c *module.Context) {
	if dialog := m.sshAuthDialog; dialog != nil {
		if m.page != "rdp" || m.ssh != dialog.session || m.ssh.challenge != dialog.challenge {
			m.clearSSHAuthDialog(c)
			return
		}
		if dialog.focus {
			content := c.Content()
			if control, ok := content.HTMLControl(content.Root(), sshAnswerID(0)); ok {
				dialog.focus = !content.Focus(control)
			}
		}
		if state, ok := c.Content().Resource[*input.State](); ok && state.KeyPressed(input.KeyEscape) &&
			!state.KeyPressedDuringComposition(input.KeyEscape) {
			m.finishSSHAuth(c, false)
		}
		return
	}
	if m.page == "rdp" && m.ssh != nil && m.ssh.challenge != nil && m.confirm == "" {
		m.showSSHAuthDialog(c)
	}
}

func (m *Mod) showSSHAuthDialog(c *module.Context) {
	request := m.ssh.challenge
	dialog := &sshAuthDialog{
		session: m.ssh, challenge: request, focus: true,
		answers: make([]string, len(request.prompts)), otpIndex: -1,
	}
	m.sshAuthDialog = dialog
	m.requestConfirm("ssh-auth", "SSH 验证", "")
	var description []string
	for _, message := range []string{request.name, request.instruction} {
		if text := sshPromptText(message); text != "" {
			description = append(description, text)
		}
	}
	m.text("confirm-ssh-endpoint", m.ssh.endpoint)
	m.text("confirm-description", strings.Join(description, "\n"))
	m.hide("confirm-description", len(description) == 0)
	m.text("confirm-ok", m.tr("提交"))
	m.class("confirm-ok", "primary")

	customPrompts := m.vault.Settings().SSHOTPPrompts
	list := m.node("confirm-ssh-prompts")
	for i, prompt := range request.prompts {
		id := sshAnswerID(i)
		row := m.node("ssh-answer-template").Clone()
		label, _ := row.FindByID("ssh-answer-label")
		field, _ := row.FindByID("ssh-answer-field")
		label.RemoveAttribute("id")
		label.SetAttribute("for", id)
		label.SetText(sshPromptText(prompt))
		field.SetAttribute("id", id)
		if !request.echoes[i] {
			field.SetAttribute("type", "password")
		}
		if isSSHOTP(prompt, customPrompts) {
			if dialog.otpIndex == -1 {
				dialog.otpIndex = i
			} else {
				dialog.otpIndex = -2
			}
		}
		list.Append(row)
	}
	m.hide("confirm-ssh", false)
	m.hide("confirm-ssh-fill", dialog.otpIndex < 0 || m.ssh.authenticatorRef == "")
	if request.codeError != nil {
		m.toast(request.codeError)
	} else if m.ssh.autoFill && dialog.otpIndex >= 0 {
		m.fillSSHAuthCode(c)
	}
	m.dirty = true
}

func sshPromptText(value string) string {
	value = strings.ToValidUTF8(value, "�")
	if runes := []rune(value); len(runes) > 1024 {
		value = string(runes[:1024])
	}
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, value))
}

func normalizeSSHOTPPrompt(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	prompt = strings.TrimSpace(strings.TrimRight(prompt, ":："))
	if strings.HasPrefix(prompt, "[") && strings.HasSuffix(prompt, "]") {
		prompt = strings.TrimSpace(prompt[1 : len(prompt)-1])
	}
	return strings.ToLower(prompt)
}

func isSSHOTP(prompt, customPrompts string) bool {
	prompt = normalizeSSHOTPPrompt(prompt)
	switch prompt {
	case "":
		return false
	case "verification code", "one-time verification code", "authenticator code",
		"one-time code", "one time password", "one-time password", "otp", "otp code", "totp",
		"totp code", "验证码", "动态验证码", "驗證碼", "動態驗證碼", "確認コード", "認証コード":
		return true
	}
	for custom := range strings.SplitSeq(customPrompts, "\n") {
		if normalizeSSHOTPPrompt(custom) == prompt {
			return true
		}
	}
	return false
}

func (m *Mod) sshAuthInput(id, value string) {
	prefix, ok := strings.CutPrefix(id, "confirm-ssh-answer-")
	if !ok || m.sshAuthDialog == nil {
		return
	}
	dialog := m.sshAuthDialog
	index, err := strconv.Atoi(prefix)
	if err != nil || index < 0 || index >= len(dialog.answers) {
		return
	}
	if index == dialog.otpIndex && dialog.answers[index] != value {
		dialog.expires = time.Time{}
	}
	dialog.answers[index] = value
}

func (m *Mod) fillSSHAuthCode(c *module.Context) bool {
	dialog := m.sshAuthDialog
	if dialog == nil || dialog.otpIndex < 0 || dialog.session.authenticatorRef == "" {
		return false
	}
	code, expires, err := sshAuthCode(dialog.session.authenticatorRef)
	if err != nil {
		m.toast(err)
		return false
	}
	dialog.answers[dialog.otpIndex] = code
	dialog.expires = expires
	m.setSSHAnswer(c, dialog.otpIndex, code)
	m.dirty = true
	return true
}

func sshAuthCode(ref string) (string, time.Time, error) {
	token, err := store.LoadSSHAuthenticator(ref)
	if err != nil {
		return "", time.Time{}, err
	}
	defer clear(token.Secret)
	now := time.Now()
	code, err := token.Code(now)
	if err != nil {
		return "", time.Time{}, sshAuthenticatorImportError(err)
	}
	period := int64(token.Period)
	return code, time.Unix((now.Unix()/period+1)*period, 0), nil
}

func (m *Mod) setSSHAnswer(c *module.Context, index int, value string) {
	id := sshAnswerID(index)
	if field, ok := m.node("confirm-ssh-prompts").FindByID(id); ok {
		field.SetAttribute("value", value)
	}
	content := c.Content()
	if control, ok := content.HTMLControl(content.Root(), id); ok {
		content.SetControlValue(control, value)
	}
}

func (m *Mod) finishSSHAuth(c *module.Context, submit bool) {
	dialog := m.sshAuthDialog
	if dialog == nil {
		return
	}
	if dialog.session == m.ssh && dialog.session.challenge == dialog.challenge {
		var answers []string
		if submit {
			if !dialog.expires.IsZero() && !time.Now().Before(dialog.expires) && !m.fillSSHAuthCode(c) {
				return
			}
			answers = dialog.answers
		}
		dialog.session.challenge = nil
		dialog.challenge.replies <- answers
	}
	m.clearSSHAuthDialog(c)
}

func (m *Mod) clearSSHAuthDialog(c *module.Context) {
	if dialog := m.sshAuthDialog; dialog != nil {
		for i := range dialog.answers {
			m.setSSHAnswer(c, i, "")
		}
	}
	m.sshAuthDialog = nil
	m.node("confirm-ssh-prompts").Clear()
	m.hide("confirm-ssh", true)
	m.hide("confirm-ssh-fill", true)
	m.hide("confirm-modal", true)
	m.confirm = ""
	m.dirty = true
}
