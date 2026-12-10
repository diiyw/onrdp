package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/scene"
	htmlui "github.com/onix-engine/onix/ui/html"
	"golang.org/x/crypto/ssh"

	"onrdp/internal/store"
)

func TestSSHJumpHostEditor(t *testing.T) {
	c, m := mountFixture(t)
	m.edit(c, "")
	m.input("field-name", "Office")
	m.input("field-address", "office.internal")
	m.input("field-user", "desktop")
	m.input("field-password", "desktop-password")
	m.click(c, "jump-enable")
	m.click(c, "edit-save")
	if m.page != "edit" || len(m.vault.Snapshot().Hosts) != 0 {
		t.Fatal("incomplete jump host was saved")
	}
	m.input("field-jump-address", "[::1]")
	m.input("field-jump-user", "gateway")
	m.input("field-jump-key", "~/.ssh/jump")
	m.input("field-jump-passphrase", "key-passphrase")
	m.click(c, "edit-save")
	h := m.vault.Snapshot().Hosts[0]
	want := store.SSHJump{Address: "::1", Port: 22, User: "gateway", KeyPath: "~/.ssh/jump", Password: "key-passphrase"}
	if h.SSHJump != want || h.Password != "desktop-password" || m.fields["jump-passphrase"] != "" {
		t.Fatal("jump credentials did not save independently")
	}
	m.edit(c, h.ID)
	if !m.jumpEnabled || m.fields["jump-passphrase"] != want.Password || m.fields["jump-password"] != "" {
		t.Fatal("editing did not restore the encrypted key settings")
	}
	m.click(c, "jump-enable")
	m.save(c)
	if h, _ := m.findHost(h.ID); h.SSHJump != (store.SSHJump{}) || h.Password != "desktop-password" {
		t.Fatal("disabling the jump host retained its settings or changed target credentials")
	}
}

func TestJumpHostContextMenu(t *testing.T) {
	c, m, runtime, world := mountRuntimeWorldSize(t, 1024, 700)
	target := store.Host{ID: "target", Name: "Target", Protocol: store.SSH, Address: "inner.test", Port: 22, User: "target", Password: "target-password"}
	password := store.Host{ID: "password", Name: "Gateway", Protocol: store.SSH, Address: "gateway.test", Port: 2222, User: "proxy", Password: "gateway-password"}
	key := store.Host{ID: "key", Name: "IPv6", Protocol: store.SSH, Group: "Lab", Address: "::1", Port: 2200, User: "lab", SSHKeyPath: "~/.ssh/lab", Password: "passphrase"}
	desktop := store.Host{ID: "desktop", Name: "Desktop", Protocol: store.VNC, Address: "vnc.test", Port: 5900}
	for _, h := range []store.Host{target, desktop} {
		if err := m.vault.SaveHost(h); err != nil {
			t.Fatal(err)
		}
	}
	m.edit(c, target.ID)
	m.click(c, "jump-enable")
	state, frame := launcherFrames(t, runtime, world)
	click := func(id string) {
		t.Helper()
		frame()
		node, _ := m.root.FindByID(id)
		bounds, ok := node.Bounds()
		if !ok {
			t.Fatalf("no visible bounds for %s", id)
		}
		x, y := float64(bounds.X+bounds.Width/2), float64(bounds.Y+bounds.Height/2)
		state.MoveMouse(x, y)
		frame()
		state.PressMouse(input.MouseLeft, x, y)
		frame()
		state.ReleaseMouse(input.MouseLeft, x, y)
		frame()
		frame()
	}
	click("jump-choose")
	if err := c.Content().SyncHTML(); err != nil {
		t.Fatal(err)
	}
	if m.picker == nil || !visible(m.node("picker-empty")) || len(m.picker.groups) != 0 {
		t.Fatal("expected an empty jump menu with only the target and a VNC host saved")
	}
	state.PressKey(input.KeyEscape)
	frame()
	state.ReleaseKey(input.KeyEscape)
	frame()
	if m.picker != nil || m.page != "edit" {
		t.Fatal("Escape did not dismiss just the jump menu")
	}
	for _, h := range []store.Host{password, key} {
		if err := m.vault.SaveHost(h); err != nil {
			t.Fatal(err)
		}
	}
	field, _ := m.node("field-jump-address").Bounds()
	// The desktop host forwards secondary clicks to the HTML surface.
	if err := runtime.HandleInput(scene.InputEvent{Entity: c.Content().Root(), Kind: scene.InputEventPress, Button: input.MouseRight,
		Device: input.PointerDeviceMouse, X: field.X + field.Width/2, Y: field.Y + field.Height/2}); err != nil {
		t.Fatal(err)
	}
	frame()
	if m.picker == nil || m.picker.trigger != "jump-choose" {
		t.Fatal("right-clicking the address did not open the saved SSH hosts")
	}
	click("pick-group:Lab")
	click("pick-jump:key")
	if m.picker != nil || m.fields["jump-passphrase"] != key.Password || m.fields["jump-password"] != "" {
		t.Fatal("choosing a private key did not fill the passphrase")
	}
	click("jump-choose")
	click("pick-jump:password")
	address, ok := c.Content().HTMLControl(c.Content().Root(), "field-jump-address")
	if !ok || htmlui.ControlValue(world, address) != password.Address || m.fields["jump-key"] != "" || m.fields["jump-passphrase"] != "" ||
		len(m.tabs) != 0 || m.page != "edit" {
		t.Fatal("choosing a password host did not replace the jump draft in the editor")
	}
	m.input("field-jump-port", "2223")
	m.save(c)
	saved, _ := m.findHost(target.ID)
	want := store.SSHJump{Address: password.Address, Port: 2223, User: password.User, Password: password.Password}
	if saved.SSHJump != want || saved.Password != target.Password {
		t.Fatal("customized jump settings or target credentials saved incorrectly")
	}
}

// The fixture accepts one direct-tcpip channel and maps a private hostname to
// the loopback target. Resolving that name in the client cannot reach it.
func testJumpServer(t *testing.T, target net.Listener) (store.SSHJump, string) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	jump := store.SSHJump{Address: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, User: "gateway", Password: "jump-password"}
	cfg := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if meta.User() != jump.User || string(password) != jump.Password {
			return nil, errors.New("incorrect jump credentials")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	go func() {
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		raw.SetDeadline(time.Now().Add(10 * time.Second))
		peer, channels, requests, err := ssh.NewServerConn(raw, cfg)
		if err != nil {
			return
		}
		defer peer.Close()
		go ssh.DiscardRequests(requests)
		ch := <-channels
		if ch == nil {
			return
		}
		var addr struct {
			Host       string
			Port       uint32
			Origin     string
			OriginPort uint32
		}
		if ch.ChannelType() != "direct-tcpip" || ssh.Unmarshal(ch.ExtraData(), &addr) != nil ||
			addr.Host != "private.invalid" || int(addr.Port) != target.Addr().(*net.TCPAddr).Port {
			ch.Reject(ssh.Prohibited, "wrong destination")
			return
		}
		dest, err := net.Dial("tcp", target.Addr().String())
		if err != nil {
			return
		}
		defer dest.Close()
		channel, requests, err := ch.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		go ssh.DiscardRequests(requests)
		go func() {
			io.Copy(dest, channel)
			dest.Close()
		}()
		io.Copy(channel, dest)
	}()
	return jump, ssh.FingerprintSHA256(signer.PublicKey())
}

func TestRDPConnectsThroughSSHJump(t *testing.T) {
	c, m := mountFixture(t)
	target, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	jump, fp := testJumpServer(t, target)
	h := store.Host{ID: "rdp", Name: "Desktop", Address: "private.invalid", Port: target.Addr().(*net.TCPAddr).Port,
		User: "desktop", Password: "desktop-password", SSHJump: jump}
	if err := m.vault.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	m.openHost(h.ID)
	defer m.closeTab(h.ID)
	deadline := time.Now().Add(5 * time.Second)
	for m.confirm != "jump-trust" && time.Now().Before(deadline) {
		m.syncJumpPrompt()
		time.Sleep(time.Millisecond)
	}
	if m.shownJumpKey == nil || m.shownJumpKey.fingerprint != fp ||
		m.shownJumpKey.endpoint != net.JoinHostPort(jump.Address, strconv.Itoa(jump.Port)) {
		t.Fatalf("missing jump fingerprint, status %v", m.client.Status())
	}
	m.click(c, "confirm-ok")
	target.SetDeadline(deadline)
	socket, err := target.Accept()
	if err != nil {
		t.Fatalf("forwarded RDP connection: %v, status %v", err, m.client.Status())
	}
	defer socket.Close()
	socket.SetDeadline(deadline)
	var header [4]byte
	if _, err := io.ReadFull(socket, header[:]); err != nil || header[0] != 3 || header[1] != 0 {
		t.Fatalf("expected RDP negotiation packet, got %x (%v)", header, err)
	}
	m.client.Close()
	if _, err := io.Copy(io.Discard, socket); err != nil {
		t.Fatalf("closing the session did not close the forward: %v", err)
	}
}
