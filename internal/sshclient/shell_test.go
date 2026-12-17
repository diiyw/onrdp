package sshclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func testKey(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, signer
}

func TestHostKeyTrust(t *testing.T) {
	dir := t.TempDir()
	_, server := testKey(t)
	_, other := testKey(t)
	endpoint := "[::1]:2222"
	prompts := 0
	accept := false
	check := HostKeyVerifier(dir, func(host, fingerprint string) bool {
		prompts++
		if host != endpoint || fingerprint != ssh.FingerprintSHA256(server.PublicKey()) {
			t.Fatal("unexpected host key prompt")
		}
		return accept
	})
	if check(endpoint, nil, server.PublicKey()) == nil {
		t.Fatal("untrusted key accepted")
	}
	accept = true
	for range 2 {
		if err := check(endpoint, nil, server.PublicKey()); err != nil {
			t.Fatal(err)
		}
	}
	if check(endpoint, nil, other.PublicKey()) == nil {
		t.Fatal("changed key accepted")
	}
	if prompts != 2 {
		t.Fatalf("got %d prompts", prompts)
	}
}

func TestInteractiveShell(t *testing.T) {
	key, identity := testKey(t)
	_, hostKey := testKey(t)
	for _, method := range []string{"password", "encrypted key", "password and TOTP", "encrypted key and TOTP"} {
		t.Run(method, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			h := Config{Endpoint: listener.Addr().String(), User: "tester", Password: "test-only"}
			cfg := &ssh.ServerConfig{}
			interactive := method == "password and TOTP" || method == "encrypted key and TOTP"
			var otp func(ssh.ConnMetadata, ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error)
			if interactive {
				otp = func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
					answers, err := challenge("", "Enter your second factor", []string{"Verification code:"}, []bool{false})
					if err != nil {
						return nil, err
					}
					if len(answers) != 1 || answers[0] != "123456" {
						return nil, errors.New("wrong verification code")
					}
					return nil, nil
				}
				h.Challenge = func(_, _ string, prompts []string, echoes []bool) ([]string, error) {
					if len(prompts) != 1 || prompts[0] != "Verification code:" || echoes[0] {
						return nil, errors.New("wrong challenge")
					}
					return []string{"123456"}, nil
				}
			}
			if method == "password" || method == "password and TOTP" {
				cfg.PasswordCallback = func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
					if c.User() == h.User && string(p) == h.Password {
						if interactive {
							return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{KeyboardInteractiveCallback: otp}}
						}
						return nil, nil
					}
					return nil, errors.New("wrong credentials")
				}
			} else {
				h.KeyPath = filepath.Join(t.TempDir(), "id_ed25519")
				block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte(h.Password))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(h.KeyPath, pem.EncodeToMemory(block), 0600); err != nil {
					t.Fatal(err)
				}
				cfg.PublicKeyCallback = func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
					if c.User() == h.User && bytes.Equal(k.Marshal(), identity.PublicKey().Marshal()) {
						return nil, nil
					}
					return nil, errors.New("wrong identity")
				}
				if interactive {
					cfg.VerifiedPublicKeyCallback = func(_ ssh.ConnMetadata, _ ssh.PublicKey, _ *ssh.Permissions, _ string) (*ssh.Permissions, error) {
						return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{KeyboardInteractiveCallback: otp}}
					}
				}
			}
			cfg.AddHostKey(hostKey)
			done := make(chan error, 1)
			go func() { done <- serveShell(listener, cfg) }()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			input := make(chan []byte, 1)
			resize := make(chan image.Point, 1)
			var output bytes.Buffer
			err = Run(ctx, h, ssh.FixedHostKey(hostKey.PublicKey()), Terminal{Size: image.Pt(80, 24), Input: input, Resize: resize, Output: &output, Ready: func(CommandRunner, FileRunner) {
				input <- []byte("hello\r")
				resize <- image.Pt(101, 35)
			}})
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if output.String() != "received hello\r" {
				t.Fatalf("output %q", output.String())
			}
		})
	}
}

// The loopback peer only accepts a PTY and interactive shell, and reports
// success after receiving both an input line and the updated window size.
func serveShell(l net.Listener, cfg *ssh.ServerConfig) error {
	raw, err := l.Accept()
	if err != nil {
		return err
	}
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	ch := <-channels
	if ch == nil || ch.ChannelType() != "session" {
		return errors.New("missing session channel")
	}
	shell, requests, err := ch.Accept()
	if err != nil {
		return err
	}
	defer shell.Close()
	for req := range requests {
		switch req.Type {
		case "pty-req":
			var p struct {
				Term                      string
				Cols, Rows, Width, Height uint32
				Modes                     string
			}
			ok := ssh.Unmarshal(req.Payload, &p) == nil && p.Term == "xterm-256color" && p.Cols == 80 && p.Rows == 24
			req.Reply(ok, nil)
		case "shell":
			req.Reply(true, nil)
		case "window-change":
			if len(req.Payload) != 16 || binary.BigEndian.Uint32(req.Payload) != 101 || binary.BigEndian.Uint32(req.Payload[4:]) != 35 {
				return errors.New("wrong resize")
			}
			buf := make([]byte, 6)
			if _, err := io.ReadFull(shell, buf); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(shell, "received %s", buf); err != nil {
				return err
			}
			_, err = shell.SendRequest("exit-status", false, make([]byte, 4))
			return err
		default:
			req.Reply(false, nil)
		}
	}
	return errors.New("shell closed early")
}
