package app

import (
	"bytes"
	"context"
	"image"
	"io"
	"strings"
	"sync"

	"github.com/charmbracelet/x/vt"
	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/sshclient"
	"onrdp/internal/store"
)

type sshEvent struct {
	data        []byte
	state       rdpclient.State
	err         error
	fingerprint string
	challenge   *sshChallenge
}

type sshTerminal struct {
	*vt.Emulator     // Screen contents and modes belong to the window thread.
	ctx              context.Context
	cancel           context.CancelFunc
	events           chan sshEvent
	trust            chan bool
	resize           chan image.Point
	workers          sync.WaitGroup
	wake             func()
	offset           int
	selection        sshSelection
	repaint          bool
	fingerprint      string
	challenge        *sshChallenge
	authenticatorRef string
	autoFill         bool
	autoSubmit       bool // Only the authentication worker reads or writes this.
	endpoint         string
	screen           *image.RGBA
}

func (m *Mod) renderSSHCredentials() {
	key := strings.TrimSpace(m.fields["ssh-key"]) != ""
	m.hide("ssh-login", key)
	m.hide("ssh-unlock", !key)
	m.renderSSHAuthenticator()
}

func (m *Mod) connectSSH(h store.Host) {
	m.closeSSHCopyMenu()
	if m.ssh != nil {
		m.ssh.close()
	}
	ctx, cancel := context.WithCancel(context.Background())
	size := image.Pt(80, 24)
	s := &sshTerminal{
		Emulator: newSSHEmulator(size.X, size.Y), ctx: ctx, cancel: cancel,
		endpoint: h.Endpoint(), events: make(chan sshEvent, 32), trust: make(chan bool, 1),
		resize: make(chan image.Point, 1), wake: m.target.wake,
		authenticatorRef: h.SSHAuthenticator, autoFill: h.SSHAutoFill,
		autoSubmit: h.SSHAutoSubmit,
	}
	s.SetScrollbackSize(1000)
	m.ssh = s
	m.syncSSHStageBackground()
	m.status = rdpclient.Snapshot{State: rdpclient.StateConnecting}
	m.statusLine = m.statusText(m.status)
	m.dirty = true
	input := make(chan []byte, 64)
	runCtx, stop := context.WithCancelCause(ctx)
	s.workers.Go(func() {
		// Always drain terminal replies, including while the server is stalled
		// or has disconnected. The UI must be able to close the window.
		buf := make([]byte, 32768)
		for {
			n, err := s.Read(buf)
			if err != nil {
				return
			}
			if runCtx.Err() != nil {
				continue
			}
			select {
			case input <- bytes.Clone(buf[:n]):
			default:
				stop(i18n.NewError("SSH 输入缓冲区已满，连接已关闭"))
			}
		}
	})
	keyDir := m.sshHostKeyDir
	vault := m.vault
	s.workers.Go(func() {
		defer stop(nil)
		verify := sshclient.HostKeyVerifier(keyDir, func(_ string, fingerprint string) bool {
			s.post(sshEvent{fingerprint: fingerprint})
			select {
			case accepted := <-s.trust:
				return accepted
			case <-runCtx.Done():
				return false
			}
		})
		if err := h.Validate(); err != nil {
			s.post(sshEvent{state: rdpclient.StateClosed, err: err})
			return
		}
		cfg := sshclient.Config{
			Endpoint: h.Endpoint(), User: h.User, Password: h.Password, KeyPath: h.SSHKeyPath,
			Challenge: func(name, instruction string, prompts []string, echoes []bool) ([]string, error) {
				return s.requestChallenge(runCtx, name, instruction, prompts, echoes, vault.Settings().SSHOTPPrompts)
			},
		}
		err := sshclient.Run(runCtx, cfg, verify, sshclient.Terminal{
			Size: size, Resize: s.resize, Input: input, Output: s,
			Ready: func() { s.post(sshEvent{state: rdpclient.StateConnected}) },
		})
		if cause := context.Cause(runCtx); cause != nil {
			err = cause
		}
		s.post(sshEvent{state: rdpclient.StateClosed, err: err})
	})
}

func (s *sshTerminal) close() {
	s.cancel()
	// Close the pipe first so Read finishes before Emulator.Close changes
	// the emulator's state. No network worker owns the screen.
	s.InputPipe().(io.Closer).Close()
	s.workers.Wait()
	s.Emulator.Close()
}

func (s *sshTerminal) post(event sshEvent) bool {
	select {
	case <-s.ctx.Done():
		return false
	case s.events <- event:
		if s.wake != nil {
			s.wake()
		}
		return true
	}
}

// Write receives stdout and stderr from the SSH session. The bounded queue
// applies backpressure until the next frame consumes the bytes.
func (s *sshTerminal) Write(p []byte) (int, error) {
	if !s.post(sshEvent{data: bytes.Clone(p)}) {
		return 0, s.ctx.Err()
	}
	return len(p), nil
}

func (tab *connectionTab) drainSSH() {
	s := tab.ssh
	for range len(s.events) {
		event := <-s.events
		switch {
		case event.data != nil:
			s.writeOutput(event.data)
		case event.fingerprint != "":
			s.fingerprint = event.fingerprint
		case event.challenge != nil:
			s.challenge = event.challenge
		default:
			tab.status = rdpclient.Snapshot{State: event.state, Error: event.err}
			if event.state == rdpclient.StateClosed {
				s.fingerprint = ""
				s.challenge = nil
			}
			s.repaint = true
		}
	}
}

func (m *Mod) updateSSH() {
	s := m.ssh
	m.drainSSH()
	if s.fingerprint != "" && m.confirm == "" {
		m.requestConfirm("ssh-trust", "信任此 SSH 主机？", "请向主机管理员核对 %s 的 SHA-256 指纹：%s", s.endpoint, s.fingerprint)
	}
	if m.status.State == rdpclient.StateClosed && m.confirm == "ssh-trust" {
		m.confirm = ""
		m.hide("confirm-modal", true)
	}
	if line := m.statusText(m.status); m.statusLine != line {
		m.statusLine = line
		m.dirty = true
	}
	if m.status.State != rdpclient.StateConnected {
		m.closeSSHCopyMenu()
		return
	}
	if s.selection.anchor == s.selection.end {
		m.closeSSHCopyMenu()
	}
	if bounds, ok := m.node("rdp-stage").Bounds(); ok && bounds.Width > 0 && bounds.Height > 0 {
		width, height := int(bounds.Width)-2*sshPadding, int(bounds.Height)-2*sshPadding
		size := image.Pt(min(max(width/sshCellWidth, 1), 360), min(max(height/sshCellHeight, 1), 180))
		if size.X != s.Width() || size.Y != s.Height() {
			m.closeSSHCopyMenu()
			s.clearSelection()
			s.Resize(size.X, size.Y)
			select {
			case <-s.resize:
			default:
			}
			s.resize <- size
			s.repaint = true
		}
	}
	if s.repaint {
		s.repaint = false
		frame, err := s.render()
		if err != nil {
			s.cancel()
			m.status = rdpclient.Snapshot{State: rdpclient.StateClosed, Error: err}
			m.dirty = true
			return
		}
		w, h := frame.Rect.Dx(), frame.Rect.Dy()
		m.applySessionFrame([]rdpclient.Region{{Width: w, Height: h, Pixels: frame.Pix}}, w, h, 0)
		m.syncSSHStageBackground()
	}
}
