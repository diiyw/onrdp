//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios) || (windows && (amd64 || arm64))

package rustdesk

import (
	"strings"
	"time"

	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/rustdesk/winsession"
)

// WindowsSessions exposes only the active desktop's pending request.
func (c *Client) WindowsSessions() *winsession.Prompt {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil {
		return nil
	}
	return c.active.prompt
}

// SelectWindowsSession answers once. An empty SID cancels without choosing a user.
func (c *Client) SelectWindowsSession(id uint64, sid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.active
	if s == nil || s.prompt == nil || s.prompt.ID != id {
		return
	}
	choice, ok := s.prompt.Find(sid)
	if !ok && sid != "" {
		return
	}
	s.prompt = nil
	s.answer <- choice
}

func (c *Client) askWindowsSession(s *session, p *winsession.Prompt) <-chan winsession.Session {
	answer := make(chan winsession.Session, 1)
	c.mu.Lock()
	if c.active == s {
		s.prompt, s.answer = p, answer
	}
	c.mu.Unlock()
	c.notify()
	return answer
}

func (s *session) selectWindowsSession(core *core, sid string) error {
	if core.selectSession == nil {
		return i18n.NewError("请更新 RustDesk 核心库以选择 Windows 会话")
	}
	_, err := s.call(func(port int64) {
		core.selectSession(port, core.bytes(s.id[:]), core.str(sid))
	})
	return err
}

func isSessionSwitchReset(msg event) bool {
	switch msg.Type {
	case "error", "relay-hint", "relay-hint2":
		return msg.Text == "Reset by the peer" ||
			strings.Contains(strings.ToLower(msg.Text), "connection reset by peer") ||
			strings.Contains(msg.Text, "os error 10054")
	}
	return false
}

func (c *Client) beginDesktopReconnect(s *session) {
	c.mu.Lock()
	if c.active != s {
		c.mu.Unlock()
		return
	}
	c.status = rdpclient.Snapshot{State: rdpclient.StateConnecting, Generation: c.status.Generation}
	s.fresh = false
	if s.video != nil {
		s.video.streaming = false
	}
	// Never replay queued login input on the new desktop.
	s.heldModifiers = 0
	s.mu.Lock()
	s.inputs = nil
	s.mu.Unlock()
	c.mu.Unlock()
	c.notify()
}

func (s *session) reconnectWindowsSession(core *core) error {
	// Give the new Windows worker a moment to take over the connection.
	select {
	case <-s.ctx.Done():
		return s.ctx.Err()
	case <-time.After(time.Second):
	}
	_, err := s.call(func(port int64) {
		core.reconnect(port, core.bytes(s.id[:]), false)
	})
	return err
}
