package app

import (
	"bytes"
	"context"
	"image"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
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
	runCommand  sshclient.CommandRunner
	runFile     sshclient.FileRunner
	fingerprint string
	challenge   *sshChallenge
	paste       *sshClipboardSnapshot
	expirePaste *sshClipboardSnapshot
}

type sshInput struct {
	data      []byte
	clipboard *sshClipboardReply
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
	wheelRemainder   float32
	mouseModes       map[ansi.Mode]struct{}
	mouseWheel       float32
	appCursorKeys    bool
	selection        sshSelection
	keyPresses       []sshKeyPress
	repaint          bool
	cursorBlinkAt    time.Time
	cursorBlinkPos   image.Point
	cursorBlinkOff   bool
	fingerprint      string
	challenge        *sshChallenge
	authenticatorRef string
	autoFill         bool
	autoSubmit       bool // Only the authentication worker reads or writes this.
	endpoint         string
	screen           *image.RGBA
	clipboard        sshClipboard
	queueInput       func(sshInput)
	runCommand       sshclient.CommandRunner
}

func (m *Mod) renderSSHCredentials() {
	key := strings.TrimSpace(m.fields["ssh-key"]) != ""
	m.hide("ssh-login", key)
	m.hide("ssh-unlock", !key)
	m.renderSSHAuthenticator()
}

func (m *Mod) connectSSH(h store.Host) {
	dial := m.localJumpDialer(h)
	keyDir, vault := m.sshHostKeyDir, m.vault
	m.startSSHTerminal(h, func(ctx context.Context, s *sshTerminal, size image.Point, input <-chan []byte) error {
		verify := sshclient.HostKeyVerifier(keyDir, func(_ string, fingerprint string) bool {
			s.post(sshEvent{fingerprint: fingerprint})
			select {
			case accepted := <-s.trust:
				return accepted
			case <-ctx.Done():
				return false
			}
		})
		if err := h.Validate(); err != nil {
			return err
		}
		cfg := sshclient.Config{Dial: dial,
			Endpoint: h.Endpoint(), User: h.User, Password: h.Password, KeyPath: h.SSHKeyPath,
			Challenge: func(name, instruction string, prompts []string, echoes []bool) ([]string, error) {
				return s.requestChallenge(ctx, name, instruction, prompts, echoes, vault.Settings().SSHOTPPrompts)
			},
		}
		return sshclient.Run(ctx, cfg, verify, sshclient.Terminal{
			Size: size, Resize: s.resize, Input: input, Output: s,
			Ready: func(run sshclient.CommandRunner, files sshclient.FileRunner) {
				s.post(sshEvent{state: rdpclient.StateConnected, runCommand: run, runFile: files})
			},
		})
	})
}

func (m *Mod) startSSHTerminal(h store.Host, run func(context.Context, *sshTerminal, image.Point, <-chan []byte) error) {
	m.closeSSHCopyMenu()
	if m.ssh != nil {
		if m.files != nil {
			m.files.stop()
		}
		m.ssh.close()
		m.closeFiles()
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
	s.SetScrollbackSize(m.vault.Settings().SSHScrollbackLines)
	m.ssh = s
	m.syncSSHStageBackground()
	m.status = rdpclient.Snapshot{State: rdpclient.StateConnecting}
	m.statusLine = m.statusText(m.status)
	m.dirty = true
	runCtx, stop := context.WithCancelCause(ctx)
	queued := make(chan sshInput, 64)
	s.queueInput = func(event sshInput) {
		if runCtx.Err() != nil {
			return
		}
		select {
		case queued <- event:
		default:
			stop(i18n.NewError("SSH 输入缓冲区已满，连接已关闭"))
		}
	}
	vault := m.vault
	s.mouseModes = make(map[ansi.Mode]struct{})
	s.SetCallbacks(vt.Callbacks{
		EnableMode: func(mode ansi.Mode) {
			switch mode {
			case ansi.ModeCursorKeys:
				s.appCursorKeys = true
			case sshPasteMode:
				s.clipboard.enabled = true
			case ansi.ModeMouseX10, ansi.ModeMouseNormal, ansi.ModeMouseHighlight, ansi.ModeMouseButtonEvent, ansi.ModeMouseAnyEvent:
				s.mouseModes[mode] = struct{}{}
			}
		},
		DisableMode: func(mode ansi.Mode) {
			switch mode {
			case ansi.ModeCursorKeys:
				s.appCursorKeys = false
			case sshPasteMode:
				s.resetClipboardMode()
			}
			if _, tracked := s.mouseModes[mode]; tracked {
				delete(s.mouseModes, mode)
				if len(s.mouseModes) == 0 {
					s.mouseWheel = 0
				}
			}
		},
	})
	s.installClipboardHandlers(func() bool { return vault.Settings().Clipboard })
	input := make(chan []byte)
	s.workers.Go(func() {
		// Keep each clipboard reply together and apply network backpressure
		// here, while the UI and emulator continue accepting input.
		send := func(data []byte) bool {
			select {
			case input <- data:
				return true
			case <-runCtx.Done():
				return false
			}
		}
		for {
			select {
			case <-runCtx.Done():
				return
			case event := <-queued:
				if event.clipboard != nil {
					if !event.clipboard.send(send) {
						return
					}
				} else if !send(event.data) {
					return
				}
			}
		}
	})
	s.workers.Go(func() {
		// Always drain terminal replies, including while the server is stalled
		// or has disconnected. The UI must be able to close the window.
		buf := make([]byte, 32768)
		for {
			n, err := s.Read(buf)
			if err != nil {
				return
			}
			if n > 0 {
				s.queueInput(sshInput{data: bytes.Clone(buf[:n])})
			}
		}
	})
	s.workers.Go(func() {
		defer stop(nil)
		err := run(runCtx, s, size, input)
		if cause := context.Cause(runCtx); cause != nil {
			err = cause
		}
		s.post(sshEvent{state: rdpclient.StateClosed, err: err})
	})
}

func (s *sshTerminal) close() {
	s.clearClipboardPaste()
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
		case event.paste != nil:
			if tab.status.State == rdpclient.StateConnected {
				s.offerClipboardPaste(event.paste)
			}
		case event.expirePaste != nil:
			if event.expirePaste == s.clipboard.offer {
				s.clearClipboardPaste()
			}
		default:
			tab.status = rdpclient.Snapshot{State: event.state, Error: event.err}
			s.runCommand = event.runCommand
			if event.runFile != nil {
				tab.openFiles(event.runFile)
			}
			if event.state == rdpclient.StateClosed {
				tab.closeFiles()
				s.fingerprint = ""
				s.challenge = nil
				s.clearClipboardPaste()
			}
			s.repaint = true
		}
	}
}

func (m *Mod) updateSSH() {
	s := m.ssh
	s.syncScrollbackLimit(m.vault.Settings().SSHScrollbackLines)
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
	m.updateSSHFrame()
}

func (m *Mod) updateSSHFrame() {
	s := m.ssh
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
	if deadline := s.updateCursorBlink(time.Now()); !deadline.IsZero() && m.host != nil && m.host.WakeAt != nil {
		m.host.WakeAt(deadline)
	}
	if s.repaint {
		m.paintSSH()
		m.syncSSHStageBackground()
	}
}

func (m *Mod) paintSSH() {
	s := m.ssh
	s.repaint = false
	frame, err := s.render()
	if err != nil {
		s.cancel()
		m.status = rdpclient.Snapshot{State: rdpclient.StateClosed, Error: err}
		m.dirty = true
		return
	}
	w, h := frame.Rect.Dx(), frame.Rect.Dy()
	m.frame.display.Pixels = frame.Pix
	m.applySessionFrame([]rdpclient.Region{{Width: w, Height: h, Pixels: frame.Pix}}, w, h, 0)
}
