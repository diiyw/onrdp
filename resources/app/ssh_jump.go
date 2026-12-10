package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/onix-engine/onix/module"
	"github.com/onix-engine/onix/scene"

	"onrdp/internal/i18n"
	"onrdp/internal/relay"
	"onrdp/internal/sshclient"
	"onrdp/internal/store"
)

type jumpKeyRequest struct {
	endpoint, fingerprint string
	reply                 func(bool)
}

// Each connection owns its prompt, including while its tab is in the background.
type jumpKeyPrompt struct {
	request atomic.Pointer[jumpKeyRequest]
	wake    func()
}

func (p *jumpKeyPrompt) publish(key relay.JumpKey, reply func(bool)) *jumpKeyRequest {
	r := &jumpKeyRequest{key.Endpoint, key.Fingerprint, reply}
	p.request.Store(r)
	p.wake()
	return r
}

func (p *jumpKeyPrompt) confirm(ctx context.Context, key relay.JumpKey) bool {
	answer := make(chan bool, 1)
	r := p.publish(key, func(ok bool) { answer <- ok })
	defer p.request.CompareAndSwap(r, nil)
	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		return false
	}
}

func (m *Mod) syncJumpPrompt() {
	var request *jumpKeyRequest
	if m.page == "rdp" && m.jumpPrompt != nil {
		request = m.jumpPrompt.request.Load()
	}
	if m.confirm == "jump-trust" && request != m.shownJumpKey {
		m.confirm = ""
		m.shownJumpKey = nil
		m.hide("confirm-modal", true)
	}
	if m.confirm == "" && request != nil {
		m.shownJumpKey = request
		m.requestConfirm("jump-trust", "信任此 SSH 跳板机？", "请向主机管理员核对 %s 的 SHA-256 指纹：%s", request.endpoint, request.fingerprint)
	}
}

func (m *Mod) answerJumpPrompt(ok bool) {
	r := m.shownJumpKey
	m.shownJumpKey = nil
	if r != nil && m.jumpPrompt != nil && m.jumpPrompt.request.CompareAndSwap(r, nil) {
		r.reply(ok)
	}
}

func jumpDialer(j store.SSHJump, keyDir string, persist bool, confirm func(context.Context, relay.JumpKey) bool) func(context.Context, string) (net.Conn, error) {
	if j == (store.SSHJump{}) {
		return nil
	}
	jump := sshclient.Config{Endpoint: net.JoinHostPort(j.Address, strconv.Itoa(j.Port)), User: j.User, Password: j.Password, KeyPath: j.KeyPath}
	verifier := sshclient.SessionHostKeyVerifier
	if persist {
		verifier = sshclient.HostKeyVerifier
	}
	return func(ctx context.Context, endpoint string) (net.Conn, error) {
		verify := verifier(keyDir, func(address, fingerprint string) bool {
			return confirm(ctx, relay.JumpKey{Endpoint: address, Fingerprint: fingerprint})
		})
		conn, err := sshclient.DialThroughJump(ctx, jump, verify, endpoint)
		var message *i18n.Error
		if err != nil && !errors.As(err, &message) {
			return nil, fmt.Errorf("SSH %s: %w", jump.Endpoint, err)
		}
		return conn, err
	}
}

func (m *Mod) localJumpDialer(h store.Host) func(context.Context, string) (net.Conn, error) {
	m.jumpPrompt = nil
	if h.SSHJump == (store.SSHJump{}) {
		return nil
	}
	m.jumpPrompt = &jumpKeyPrompt{wake: m.target.wake}
	return jumpDialer(h.SSHJump, m.sshHostKeyDir, true, m.jumpPrompt.confirm)
}

func relayJumpDialer(j store.SSHJump, keyDir string, conn *relay.Conn, trust <-chan bool) func(context.Context, string) (net.Conn, error) {
	return jumpDialer(j, keyDir, false, func(ctx context.Context, key relay.JumpKey) bool {
		if !conn.SupportsJumpKeyPrompt() {
			return false
		}
		if err := conn.Send(relay.Update{JumpKey: &key}); err != nil {
			return false
		}
		select {
		case ok := <-trust:
			return ok
		case <-ctx.Done():
			return false
		}
	})
}

func (m *Mod) renderJumpFields() {
	m.toggle("jump-enable", m.jumpEnabled)
	m.hide("jump-fields", !m.jumpEnabled)
	key := strings.TrimSpace(m.fields["jump-key"]) != ""
	m.hide("jump-unlock", !key)
	m.hide("jump-login", key)
	m.dirty = true
}

// Native secondary clicks arrive on the HTML surface in viewport coordinates.
func (m *Mod) jumpAddressContains(c *module.Context, x, y float32) bool {
	content := c.Content()
	form, _ := content.HTMLNode(content.Root(), "form-content")
	viewport, visible := form.Bounds()
	if !visible || !containsPoint(viewport, x, y) {
		return false
	}
	if area, ok := form.ScrollContainer(); ok {
		if scroll, ok := content.Get[scene.UIScroll](area); ok {
			x -= scroll.Position[0]
			y -= scroll.Position[1]
		}
	}
	field, visible := m.node("field-jump-address").Bounds()
	return visible && containsPoint(field, x, y)
}

func jumpEditorFields(jump store.SSHJump) map[string]string {
	port := jump.Port
	if port == 0 {
		port = 22
	}
	password, passphrase := jump.Password, ""
	if jump.KeyPath != "" {
		password, passphrase = "", jump.Password
	}
	return map[string]string{
		"jump-address": jump.Address, "jump-port": strconv.Itoa(port), "jump-user": jump.User,
		"jump-key": jump.KeyPath, "jump-password": password, "jump-passphrase": passphrase,
	}
}

func (m *Mod) chooseJumpHost(c *module.Context, id string) {
	if m.picker == nil || m.picker.trigger != "jump-choose" {
		return
	}
	m.closeHostPicker()
	host, ok := m.findHost(id)
	if !ok || host.Protocol != store.SSH || host.ID == m.draft.ID {
		return
	}
	jump := store.SSHJump{Address: host.Address, Port: host.Port, User: host.User, KeyPath: host.SSHKeyPath, Password: host.Password}
	for name, value := range jumpEditorFields(jump) {
		m.fields[name] = value
		m.node("field-"+name).SetAttribute("value", value)
		m.pendingHostFields[name] = struct{}{}
	}
	m.renderJumpFields()
	if err := c.Content().SyncHTML(); err != nil {
		m.toast(err)
	}
	m.syncHostFields(c)
	if field, ok := c.Content().HTMLControl(c.Content().Root(), "field-jump-address"); ok {
		c.Content().Focus(field)
	}
}
