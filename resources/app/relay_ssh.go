package app

import (
	"context"
	"image"

	"onrdp/internal/i18n"
	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/sshclient"
	"onrdp/internal/store"
)

func serveRelaySSH(parent context.Context, conn *relay.Conn, h store.Host, keyDir string, settings store.Settings) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	events := make(chan relay.Input, 32)
	inputs := make(chan []byte, 32)
	resize := make(chan image.Point, 1)
	answers := make(chan []string, 1)
	trust := make(chan bool, 1)
	jumpTrust := make(chan bool, 1)
	go readRelayInputs(ctx, conn, events, cancel)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case event := <-events:
				switch event.Kind {
				case "terminal":
					select {
					case inputs <- event.Data:
					case <-ctx.Done():
						return
					}
				case "resize":
					size := image.Pt(min(max(event.X, 1), 360), min(max(event.Y, 1), 180))
					select {
					case <-resize:
					default:
					}
					resize <- size
				case "trust", "jump-trust":
					replies := trust
					if event.Kind == "jump-trust" {
						replies = jumpTrust
					}
					select {
					case replies <- event.Down:
					default:
					}
				case "answers":
					select {
					case answers <- event.Answers:
					default:
					}
				}
			}
		}
	}()
	verify := sshclient.SessionHostKeyVerifier(keyDir, func(_, fingerprint string) bool {
		if err := conn.Send(relay.Update{Fingerprint: fingerprint}); err != nil {
			return false
		}
		select {
		case decision := <-trust:
			return decision
		case <-ctx.Done():
			return false
		}
	})
	autoSubmit := h.SSHAutoSubmit && h.SSHAuthenticator != ""
	cfg := sshclient.Config{Endpoint: h.Endpoint(), User: h.User, Password: h.Password, KeyPath: h.SSHKeyPath}
	cfg.Dial = relayJumpDialer(h.SSHJump, keyDir, conn, jumpTrust)
	cfg.Challenge = func(name, instruction string, prompts []string, echoes []bool) ([]string, error) {
		if len(prompts) == 0 {
			return nil, nil
		}
		if len(prompts) > 16 || len(prompts) != len(echoes) {
			return nil, i18n.NewError("SSH 服务器发来的验证请求无效")
		}
		if autoSubmit && len(prompts) == 1 && isSSHOTP(prompts[0], settings.SSHOTPPrompts) {
			autoSubmit = false
			if code, _, err := sshAuthCode(h.SSHAuthenticator); err == nil {
				return []string{code}, nil
			}
		}
		challenge := &relay.Challenge{Name: name, Instruction: instruction, Prompts: prompts, Echoes: echoes}
		if err := conn.Send(relay.Update{Challenge: challenge}); err != nil {
			return nil, err
		}
		select {
		case reply := <-answers:
			if reply == nil {
				return nil, i18n.NewError("已取消 SSH 验证")
			}
			return reply, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	err := sshclient.Run(ctx, cfg, verify, sshclient.Terminal{
		Size: image.Pt(80, 24), Input: inputs, Resize: resize,
		Output: relayTerminalOutput{conn, cancel},
		Ready: func(sshclient.CommandRunner, sshclient.FileRunner) {
			if err := conn.Send(relay.Update{State: "connected"}); err != nil {
				cancel()
			}
		},
	})
	_ = sendRelayClosed(conn, err)
}

type relayTerminalOutput struct {
	conn   *relay.Conn
	cancel context.CancelFunc
}

func (o relayTerminalOutput) Write(p []byte) (int, error) {
	if err := o.conn.Send(relay.Update{Terminal: p}); err != nil {
		o.cancel()
		return 0, err
	}
	return len(p), nil
}

func runRelaySSH(ctx context.Context, server *relayConnection, id string, s *sshTerminal, input <-chan []byte, prompt *jumpKeyPrompt) error {
	defer prompt.request.Store(nil)
	conn, err := server.peer.Open(ctx, id)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	jumpTrust := make(chan bool, 1)
	challenges := make(chan *sshChallenge, 1)
	go func() {
		defer conn.Close()
		var replies <-chan []string
		for {
			var event relay.Input
			select {
			case <-ctx.Done():
				return
			case data := <-input:
				event = relay.Input{Kind: "terminal", Data: data}
			case size := <-s.resize:
				event = relay.Input{Kind: "resize", X: size.X, Y: size.Y}
			case accepted := <-jumpTrust:
				event = relay.Input{Kind: "jump-trust", Down: accepted}
			case accepted := <-s.trust:
				event = relay.Input{Kind: "trust", Down: accepted}
			case challenge := <-challenges:
				replies = challenge.replies
				continue
			case reply := <-replies:
				replies = nil
				event = relay.Input{Kind: "answers", Answers: reply}
			}
			if err := conn.Send(event); err != nil {
				return
			}
		}
	}()
	for {
		var update relay.Update
		if err := conn.Receive(&update, relay.MaxPacket); err != nil {
			return relay.ErrConnection
		}
		switch {
		case update.State == "closed":
			return relaySessionError(update.Error)
		case update.State == "connected":
			if !s.post(sshEvent{state: rdpclient.StateConnected}) {
				return ctx.Err()
			}
		case update.JumpKey != nil:
			prompt.publish(*update.JumpKey, func(ok bool) {
				select {
				case jumpTrust <- ok:
				default:
				}
			})
		case update.Fingerprint != "":
			if !s.post(sshEvent{fingerprint: update.Fingerprint}) {
				return ctx.Err()
			}
		case update.Challenge != nil:
			c := update.Challenge
			if len(c.Prompts) == 0 || len(c.Prompts) > 16 || len(c.Prompts) != len(c.Echoes) {
				return relay.ErrConnection
			}
			challenge := &sshChallenge{
				name: c.Name, instruction: c.Instruction, prompts: c.Prompts, echoes: c.Echoes, replies: make(chan []string, 1),
			}
			if !s.post(sshEvent{challenge: challenge}) {
				return ctx.Err()
			}
			select {
			case challenges <- challenge:
			case <-ctx.Done():
				return ctx.Err()
			}
		case update.Terminal != nil:
			if _, err := s.Write(update.Terminal); err != nil {
				return err
			}
		}
	}
}
