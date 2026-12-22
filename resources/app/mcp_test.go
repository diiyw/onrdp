package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onix-engine/onix/module"
	"golang.org/x/crypto/ssh"
	"onrdp/internal/mcpserver"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/sshclient"
	"onrdp/internal/store"
)

func TestMCPControlsSavedVNCSession(t *testing.T) {
	dir := t.TempDir()
	c, mod, runtime, _ := mountRuntimeWithVault(t, fixtureWidth, fixtureHeight, nil, dir)
	if mod.mcp.server != nil {
		t.Fatal("MCP started with default settings")
	}

	vnc, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer vnc.Close()
	ready, inputReceived := make(chan struct{}), make(chan error, 1)
	go func() { inputReceived <- runVNCFixture(vnc, ready, nil) }()
	host := store.Host{ID: "vnc", Name: "Test VNC", Protocol: store.VNC, Address: "127.0.0.1", Port: vnc.Addr().(*net.TCPAddr).Port}
	if err := mod.vault.SaveHost(host); err != nil {
		t.Fatal(err)
	}
	rdp := store.Host{ID: "rdp", Name: "Test RDP", Address: "127.0.0.1", Port: 3389, User: "test", Password: "private-test-password"}
	if err := mod.vault.SaveHost(rdp); err != nil {
		t.Fatal(err)
	}

	reserve, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer reserve.Close()
	port := strconv.Itoa(reserve.Addr().(*net.TCPAddr).Port)
	mod.click(c, "nav-settings")
	mod.click(c, "setting-mcp-enabled")
	mod.input("setting-mcp-port", port)
	mod.click(c, "setting-mcp-save")
	if mod.mcp.server != nil || mod.vault.Settings().MCP.Enabled {
		t.Fatal("saved an occupied listen port")
	}
	if err := reserve.Close(); err != nil {
		t.Fatal(err)
	}
	mod.click(c, "setting-mcp-save")
	config := mod.vault.Settings().MCP
	if mod.mcp.server == nil || !config.Enabled || config.Token == "" {
		t.Fatal("MCP did not start or save its settings")
	}
	endpoint := "http://" + mcpAddress(config) + mcpserver.Path

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request gave HTTP %d", res.StatusCode)
	}

	auth := &http.Client{Transport: mcpAuthTransport{token: config.Token}}
	for _, origin := range []string{"https://example.org", ""} {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"onrdp-test","version":"1.0.0"}}}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		want := http.StatusOK
		if origin != "" {
			request.Header.Set("Origin", origin)
			want = http.StatusForbidden
		}
		response, err := auth.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != want || want == http.StatusOK && !bytes.Contains(body, []byte(`"protocolVersion":"2025-11-25"`)) {
			t.Fatalf("legacy initialization with origin %q returned HTTP %d: %s (%v)", origin, response.StatusCode, body, err)
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "onrdp-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: auth}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 6 {
		t.Fatalf("list tools: %v, %v", tools, err)
	}
	call := mcpToolCaller(t, ctx, runtime, session)

	list := call("list_hosts", struct{}{}, false)
	payload, err := json.Marshal(list.StructuredContent)
	if err != nil || !bytes.Contains(payload, []byte("Test VNC")) ||
		!bytes.Contains(payload, []byte(`"protocol":"rdp"`)) || bytes.Contains(payload, []byte(rdp.Password)) {
		t.Fatal("unexpected host list result")
	}
	call("connect_host", mcpserver.HostArgs{HostID: "unknown"}, true)
	args := mcpserver.HostArgs{HostID: host.ID}
	call("connect_host", args, false)
	select {
	case <-ready:
	case err := <-inputReceived:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal("VNC frame did not arrive")
	}
	// Capture and control the session after leaving its tab.
	mod.click(c, "nav-settings")
	result := call("take_screenshot", args, false)
	img, ok := result.Content[0].(*mcp.ImageContent)
	if !ok || img.MIMEType != "image/png" {
		t.Fatalf("unexpected screenshot content: %#v", result.Content)
	}
	frame, err := png.Decode(bytes.NewReader(img.Data))
	if err != nil || frame.Bounds().Dx() != 2 || frame.Bounds().Dy() != 1 ||
		color.NRGBAModel.Convert(frame.At(1, 0)) != (color.NRGBA{G: 255, A: 255}) {
		t.Fatalf("unexpected screenshot: %v, %v", frame, err)
	}
	call("execute_ssh_command", mcpserver.SSHCommandArgs{HostID: host.ID, Command: "pwd"}, true)
	call("click_mouse", mcpserver.ClickArgs{HostID: host.ID, X: 2}, true)
	call("send_keyboard", mcpserver.KeyboardArgs{HostID: host.ID, Text: "a"}, false)
	call("send_keyboard", mcpserver.KeyboardArgs{HostID: host.ID, Keys: []string{"Enter"}}, false)
	call("click_mouse", mcpserver.ClickArgs{HostID: host.ID, X: 1, Button: "right"}, false)
	select {
	case err := <-inputReceived:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("VNC fixture did not receive remote input")
	}

	// Restart the module with the same vault and then turn the saved listener off.
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	c, mod, _, _ = mountRuntimeWithVault(t, fixtureWidth, fixtureHeight, nil, dir)
	if mod.mcp.server == nil || mod.vault.Settings().MCP != config {
		t.Fatal("MCP settings did not survive a remount")
	}
	mod.click(c, "nav-settings")
	mod.click(c, "setting-mcp-enabled")
	mod.click(c, "setting-mcp-save")
	if mod.mcp.server != nil || mod.vault.Settings().MCP.Enabled {
		t.Fatal("disabling MCP did not stop the listener")
	}
}

func TestMCPExecutesSSHCommands(t *testing.T) {
	t.Run("direct", func(t *testing.T) { testMCPExecutesSSHCommands(t, false) })
	t.Run("SSH jump", func(t *testing.T) { testMCPExecutesSSHCommands(t, true) })
}

func testMCPExecutesSSHCommands(t *testing.T, useJump bool) {
	host := &module.Host{}
	window := &platform.DesktopWindow{}
	defer window.Bind(host)()
	c, mod, runtime, _ := mountRuntimeWorldSizeWithHost(t, fixtureWidth, fixtureHeight, host)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	target := store.Host{ID: "ssh", Name: "Test SSH", Protocol: store.SSH, Address: "127.0.0.1",
		Port: listener.Addr().(*net.TCPAddr).Port, User: "tester", Password: "test-only"}
	var jumpFingerprint string
	if useJump {
		target.Address = "private.invalid"
		target.SSHJump, jumpFingerprint = testJumpServer(t, listener)
	}
	if err := mod.vault.SaveHost(target); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	verify := sshclient.HostKeyVerifier(mod.sshHostKeyDir, func(string, string) bool { return true })
	if err := verify(target.Endpoint(), nil, signer.PublicKey()); err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if conn.User() == target.User && string(password) == target.Password {
			return nil, nil
		}
		return nil, errors.New("unexpected SSH credentials")
	}}
	cfg.AddHostKey(signer)
	peer := make(chan error, 1)
	go func() { peer <- runMCPSSHFixture(listener, cfg) }()

	mcpListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := mcpserver.Serve(mcpListener, "1.0.0", "test-token", mod.mcp.app)
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "onrdp-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   "http://" + mcpListener.Addr().String() + mcpserver.Path,
		HTTPClient: &http.Client{Transport: mcpAuthTransport{token: "test-token"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := mcpToolCaller(t, ctx, runtime, session)
	args := mcpserver.SSHCommandArgs{HostID: target.ID, Command: "pwd"}
	call("execute_ssh_command", args, true)
	call("connect_host", mcpserver.HostArgs{HostID: target.ID}, false)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for mod.tabFor(target.ID).status.State == rdpclient.StateConnecting {
		select {
		case err := <-peer:
			t.Fatalf("SSH peer closed during connect: %v", err)
		case <-ctx.Done():
			t.Fatal("SSH connection timed out")
		case <-tick.C:
			if err := runtime.Update(.016); err != nil {
				t.Fatal(err)
			}
			if mod.confirm == "jump-trust" && mod.shownJumpKey.fingerprint == jumpFingerprint {
				mod.click(c, "confirm-ok")
			}
		}
	}
	mod.click(c, "nav-settings")
	call("execute_ssh_command", mcpserver.SSHCommandArgs{HostID: target.ID, Command: " "}, true)
	result := call("execute_ssh_command", args, false)
	payload, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var output sshclient.CommandResult
	if err := json.Unmarshal(payload, &output); err != nil {
		t.Fatal(err)
	}
	if output.Stdout != strings.Repeat("x", 64<<10) || output.Stderr != "test error\n" || output.ExitCode != 7 || !output.Truncated {
		t.Fatalf("unexpected SSH result: stdout length %d, stderr %q, exit %d, truncated %t", len(output.Stdout), output.Stderr, output.ExitCode, output.Truncated)
	}
	if len(result.Content) != 1 {
		t.Fatalf("unexpected MCP content: %d blocks", len(result.Content))
	}
	if _, ok := result.Content[0].(*mcp.TextContent); !ok {
		t.Fatalf("unexpected MCP content: %T", result.Content[0])
	}
	if tab := mod.tabFor(target.ID); tab.sessionStatus().State != rdpclient.StateConnected {
		t.Fatal("the interactive SSH session closed after executing a command")
	}
	mod.closeTab(target.ID)
	select {
	case err := <-peer:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("SSH peer did not finish")
	}
}

func runMCPSSHFixture(listener net.Listener, cfg *ssh.ServerConfig) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	peer, channels, requests, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return err
	}
	defer peer.Close()
	go ssh.DiscardRequests(requests)

	open := func() (ssh.Channel, <-chan *ssh.Request, error) {
		channel := <-channels
		if channel == nil || channel.ChannelType() != "session" {
			return nil, nil, errors.New("expected an SSH session channel")
		}
		return channel.Accept()
	}
	shell, requests, err := open()
	if err != nil {
		return err
	}
	defer shell.Close()
	for _, kind := range []string{"pty-req", "shell"} {
		req := <-requests
		if req == nil || req.Type != kind {
			return fmt.Errorf("missing shell request %s", kind)
		}
		if err := req.Reply(true, nil); err != nil {
			return err
		}
	}
	go ssh.DiscardRequests(requests)
	command, requests, err := open()
	if err != nil {
		return err
	}
	defer command.Close()
	req := <-requests
	var payload struct{ Command string }
	if req == nil || req.Type != "exec" || ssh.Unmarshal(req.Payload, &payload) != nil || payload.Command != "pwd" {
		return errors.New("missing expected SSH exec request")
	}
	if err := req.Reply(true, nil); err != nil {
		return err
	}
	if _, err := command.Write(bytes.Repeat([]byte("x"), (64<<10)+1)); err != nil {
		return err
	}
	if _, err := io.WriteString(command.Stderr(), "test error\n"); err != nil {
		return err
	}
	if _, err := command.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{7})); err != nil {
		return err
	}
	if err := command.Close(); err != nil {
		return err
	}
	if _, err := shell.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("interactive shell ended unexpectedly: %v", err)
	}
	return nil
}

func mcpToolCaller(t *testing.T, ctx context.Context, runtime *module.Runtime, session *mcp.ClientSession) func(string, any, bool) *mcp.CallToolResult {
	return func(name string, args any, wantError bool) *mcp.CallToolResult {
		t.Helper()
		type result struct {
			value *mcp.CallToolResult
			err   error
		}
		done := make(chan result, 1)
		go func() {
			reply, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
			done <- result{reply, err}
		}()
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case reply := <-done:
				if reply.err != nil || reply.value.IsError != wantError {
					t.Fatalf("%s returned %v, %v", name, reply.value, reply.err)
				}
				return reply.value
			case <-tick.C:
				if err := runtime.Update(.016); err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatalf("%s timed out: %v", name, ctx.Err())
			}
		}
	}
}

type mcpAuthTransport struct{ token string }

func (a mcpAuthTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	r := request.Clone(request.Context())
	r.Header.Set("Authorization", "Bearer "+a.token)
	return http.DefaultTransport.RoundTrip(r)
}

func runVNCFixture(listener net.Listener, ready chan<- struct{}, afterInput func(net.Conn) error) error {
	socket, err := listener.Accept()
	if err != nil {
		return err
	}
	defer socket.Close()
	_ = socket.SetDeadline(time.Now().Add(5 * time.Second))
	steps := []struct{ send, want []byte }{
		{[]byte("RFB 003.008\n"), []byte("RFB 003.008\n")},
		{[]byte{1, 1}, []byte{1}},
		{[]byte{0, 0, 0, 0}, []byte{1}},
		{[]byte{0, 2, 0, 1, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0, 0, 0, 0, 0},
			[]byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0}},
		{nil, []byte{2, 0, 0, 7, 0, 0, 0, 1, 0, 0, 0, 7, 0, 0, 0, 16, 0, 0, 0, 5, 0, 0, 0, 0, 255, 255, 255, 33, 255, 255, 254, 253}},
		{nil, []byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 1}},
		{[]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 1, 0, 0, 0, 0, 255, 0, 0, 0, 0, 255, 0, 0},
			[]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 1}},
		{nil, []byte{4, 1, 0, 0, 0, 0, 0, 'a', 4, 0, 0, 0, 0, 0, 0, 'a'}},
		{nil, []byte{4, 1, 0, 0, 0, 0, 0xff, 0x0d, 4, 0, 0, 0, 0, 0, 0xff, 0x0d}},
		{nil, []byte{5, 4, 0, 1, 0, 0, 5, 0, 0, 1, 0, 0}},
	}
	for i, step := range steps {
		if len(step.send) != 0 {
			if _, err := socket.Write(step.send); err != nil {
				return err
			}
		}
		got := make([]byte, len(step.want))
		if _, err := io.ReadFull(socket, got); err != nil {
			return fmt.Errorf("VNC step %d: %w", i, err)
		}
		if !bytes.Equal(got, step.want) {
			return fmt.Errorf("VNC step %d: got %x, want %x", i, got, step.want)
		}
		if i == 6 {
			close(ready)
		}
	}
	if afterInput != nil {
		return afterInput(socket)
	}
	return nil
}
