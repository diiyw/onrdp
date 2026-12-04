package sshclient

import (
	"context"
	"errors"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"onrdp/internal/i18n"
)

type Config struct {
	Endpoint  string
	User      string
	Password  string
	KeyPath   string
	Challenge ssh.KeyboardInteractiveChallenge
}

// Terminal connects a PTY's byte streams and resize requests to one window.
type Terminal struct {
	Size   image.Point
	Input  <-chan []byte
	Resize <-chan image.Point
	Output io.Writer
	Ready  func()
}

// The SSH library copies stdout and stderr concurrently, even for a PTY.
type terminalOutput struct {
	mu     sync.Mutex
	writer io.Writer
}

func (out *terminalOutput) Write(p []byte) (int, error) {
	out.mu.Lock()
	defer out.mu.Unlock()
	return out.writer.Write(p)
}

func authMethod(h Config) (ssh.AuthMethod, error) {
	if h.KeyPath == "" {
		return ssh.Password(h.Password), nil
	}
	path := h.KeyPath
	if strings.HasPrefix(path, "~/") {
		dir, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(dir, path[2:])
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, i18n.NewError("请选择有效的 SSH 私钥文件")
	}
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	var signer ssh.Signer
	if h.Password == "" {
		signer, err = ssh.ParsePrivateKey(key)
	} else {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(h.Password))
	}
	if err != nil {
		return nil, err
	}
	return ssh.PublicKeys(signer), nil
}

// Run returns after shell exit or cancellation, including cancellation during
// authentication. Host key verification happens before credentials are sent.
func Run(ctx context.Context, h Config, verify ssh.HostKeyCallback, term Terminal) error {
	var methods []ssh.AuthMethod
	if h.KeyPath != "" || h.Password != "" || h.Challenge == nil {
		auth, err := authMethod(h)
		if err != nil {
			return err
		}
		methods = append(methods, auth)
	}
	dialer := net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", h.Endpoint)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	const timeout = 30 * time.Second
	conn.SetDeadline(time.Now().Add(timeout))
	if h.Challenge != nil {
		interactive := ssh.KeyboardInteractive(func(name, instruction string, questions []string, echoes []bool) ([]string, error) {
			conn.SetDeadline(time.Time{})
			answers, err := h.Challenge(name, instruction, questions, echoes)
			conn.SetDeadline(time.Now().Add(timeout))
			return answers, err
		})
		methods = append(methods, ssh.RetryableAuthMethod(interactive, 3))
	}
	initialHandshake := true
	cfg := &ssh.ClientConfig{User: h.User, Auth: methods, HostKeyCallback: func(host string, addr net.Addr, key ssh.PublicKey) error {
		if !initialHandshake {
			return verify(host, addr, key)
		}
		initialHandshake = false
		// Waiting for the user to compare fingerprints has no network deadline.
		conn.SetDeadline(time.Time{})
		err := verify(host, addr, key)
		conn.SetDeadline(time.Now().Add(timeout))
		return err
	}}
	c, chans, reqs, err := ssh.NewClientConn(conn, h.Endpoint, cfg)
	if err != nil {
		var message *i18n.Error
		if errors.As(err, &message) {
			return message
		}
		return err
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	in, err := session.StdinPipe()
	if err != nil {
		return err
	}
	output := &terminalOutput{writer: term.Output}
	session.Stdout, session.Stderr = output, output
	if err := session.RequestPty("xterm-256color", term.Size.Y, term.Size.X, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		return err
	}
	if err := session.Shell(); err != nil {
		return err
	}
	conn.SetDeadline(time.Time{})
	term.Ready()
	writerCtx, stopWriter := context.WithCancel(ctx)
	written := make(chan error, 1)
	go func() {
		err := term.writeInput(writerCtx, session, in)
		if err != nil {
			conn.Close()
		}
		written <- err
	}()
	shellErr := session.Wait()
	stopWriter()
	conn.Close()
	if err := <-written; err != nil {
		return err
	}
	return shellErr
}

func (term Terminal) writeInput(ctx context.Context, session *ssh.Session, in io.WriteCloser) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case data, ok := <-term.Input:
			if !ok {
				term.Input = nil
				if err := in.Close(); err != nil {
					return err
				}
				continue
			}
			if _, err := in.Write(data); err != nil {
				return err
			}
		case size, ok := <-term.Resize:
			if !ok {
				term.Resize = nil
				continue
			}
			if err := session.WindowChange(size.Y, size.X); err != nil {
				return err
			}
		}
	}
}
