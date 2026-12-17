package app

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/store"

	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
)

func TestRelayDisplayRestoresLatestPixelsAndReusesStorage(t *testing.T) {
	_, m, _, _ := mountRuntimeWorldSize(t, 1024, 700)
	d := &relayDesktop{}
	tab := &connectionTab{client: d, frame: &frameTexture{tabID: "relay"}}
	defer tab.frame.Dispose()
	m.activateTab(tab)
	update := relay.Update{Width: 8, Height: 6, Generation: 1,
		Frame: &relay.Frame{Width: 8, Height: 6, Data: bytes.Repeat([]byte{17}, 8*6*4)}}
	flush := func() {
		t.Helper()
		if err := d.apply(update); err != nil {
			t.Fatal(err)
		}
		m.flushFrame()
		if !bytes.Equal(tab.frame.buffer, d.frame.Pix) || &tab.frame.buffer[0] == &d.frame.Pix[0] {
			t.Fatal("display must match the remote frame and be independent of network writes")
		}
	}
	flush()
	pixels := &tab.frame.buffer[0]
	texture := tab.frame.texture
	update.Frame = &relay.Frame{X: 2, Y: 1, Width: 2, Height: 2, Data: bytes.Repeat([]byte{42}, 16)}
	flush()
	if tab.frame.texture != texture || &tab.frame.buffer[0] != pixels || d.scratch != nil {
		t.Fatal("partial update replaced the display or allocated another frame")
	}
	update.Generation++
	flush()
	if tab.frame.texture == texture || &tab.frame.buffer[0] != pixels {
		t.Fatal("same-size reconnect should replace just the texture")
	}
	m.route("hosts")
	if tab.frame.texture != nil || tab.frame.buffer != nil || tab.frame.display.Pixels != nil || d.regions[0].Pixels != nil {
		t.Fatal("background tab retained display pixels")
	}
	m.activateTab(tab)
	if !bytes.Equal(tab.frame.buffer, d.frame.Pix) {
		t.Fatal("static desktop did not repaint on reactivation")
	}
	m.route("hosts")
	update.Frame.X = 0
	if err := d.apply(update); err != nil {
		t.Fatal(err)
	}
	m.activateTab(tab)
	if !bytes.Equal(tab.frame.buffer, d.frame.Pix) {
		t.Fatal("repaint lost unchanged areas or background updates")
	}
}

func TestRelayCompressedTileReuseAndValidation(t *testing.T) {
	encode := func(data []byte) []byte {
		var buf bytes.Buffer
		writer, _ := flate.NewWriter(&buf, flate.BestSpeed)
		writer.Write(data)
		writer.Close()
		return buf.Bytes()
	}
	d := &relayDesktop{}
	data := bytes.Repeat([]byte{11, 22, 33, 255}, 64)
	valid := encode(data)
	update := relay.Update{Width: 8, Height: 8, Frame: &relay.Frame{Width: 8, Height: 8, Data: valid, Compressed: true}}
	if err := d.apply(update); err != nil {
		t.Fatal(err)
	}
	decoder, pixels := d.inflater, &d.tilePixels[0]
	for _, invalid := range [][]byte{encode(data[:len(data)-1]), encode(append(data, 1)), valid[:len(valid)-1]} {
		update.Frame.Data = invalid
		if err := d.apply(update); err != relay.ErrConnection || !bytes.Equal(d.frame.Pix, data) {
			t.Fatal("invalid compressed data should be rejected before updating the image")
		}
	}
	update.Frame.Data = valid
	if err := d.apply(update); err != nil || d.inflater != decoder || &d.tilePixels[0] != pixels || d.compressed.Size() != 0 {
		t.Fatal("failed to reuse the decoder or release the compressed input")
	}
}

func TestRelayOpensRemoteHostFromLibrary(t *testing.T) {
	t.Run("direct", func(t *testing.T) { testRelayOpensRemoteHostFromLibrary(t, false) })
	t.Run("SSH jump", func(t *testing.T) { testRelayOpensRemoteHostFromLibrary(t, true) })
}

func testRelayOpensRemoteHostFromLibrary(t *testing.T, useJump bool) {
	var copiedKey string
	var completeCopy func(bool)
	clipboardHost := &module.Host{SetClipboardText: func(text string, complete func(bool)) {
		copiedKey, completeCopy = text, complete
	}}
	serverContext, server, _, _ := mountRuntimeWorldSizeWithHost(t, fixtureWidth, fixtureHeight, clipboardHost)
	clientContext, client, runtime, world := mountRuntimeWorldSize(t, 1024, 700)
	state, frame := launcherFrames(t, runtime, world)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ready := make(chan struct{})
	inputReceived := make(chan struct{})
	targetClosed := make(chan error, 1)
	go func() {
		targetClosed <- runVNCFixture(listener, ready, func(socket net.Conn) error {
			close(inputReceived)
			_, err := socket.Read(make([]byte, 1))
			return err
		})
	}()

	target := store.Host{ID: "vnc", Name: "Test VNC", Protocol: store.VNC, Address: "127.0.0.1",
		Port: listener.Addr().(*net.TCPAddr).Port, Group: "Remote hosts"}
	var jumpFingerprint string
	if useJump {
		target.Address = "private.invalid"
		target.SSHJump, jumpFingerprint = testJumpServer(t, listener)
	}
	private := store.Host{ID: "rdp", Name: "Test RDP", Address: "127.0.0.1", Port: 3389,
		User: "private-user", Password: "private-password"}
	for _, h := range []store.Host{target, private} {
		if err := server.vault.SaveHost(h); err != nil {
			t.Fatal(err)
		}
	}
	if err := client.vault.SaveHost(store.Host{ID: target.ID, Name: "Local VNC", Protocol: store.VNC, Address: "localhost", Port: 5900}); err != nil {
		t.Fatal(err)
	}

	portProbe, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := portProbe.LocalAddr().(*net.UDPAddr).Port
	portProbe.Close()
	server.click(serverContext, "nav-settings")
	server.input("setting-relay-ip", "127.0.0.1")
	server.input("setting-relay-port", strconv.Itoa(port))
	server.click(serverContext, "setting-relay-action")
	if server.relaySettings.server == nil {
		t.Fatalf("start relay: %v", server.relaySettings.err)
	}
	server.click(serverContext, "setting-relay-show-key")
	server.click(serverContext, "setting-relay-copy")
	if copiedKey != server.relaySettings.key || completeCopy == nil {
		t.Fatal("copy did not send the relay key with a completion callback")
	}
	completeCopy(false)
	if _, hidden := attribute(serverContext, "toast", "hidden"); !hidden {
		t.Fatal("copy showed a success notification after a failed clipboard write")
	}
	server.click(serverContext, "setting-relay-copy")
	completeCopy(true)
	if _, hidden := attribute(serverContext, "toast", "hidden"); hidden {
		t.Fatal("copy left the success notification hidden")
	}
	root, err := serverContext.Content().HTMLRoot(serverContext.Content().Root())
	if err != nil {
		t.Fatal(err)
	}
	toast, ok := root.FindByID("toast")
	if !ok {
		t.Fatal("copy notification node is missing")
	}
	if got, _ := toast.Serialize(); !strings.Contains(got, "已复制连接密钥") {
		t.Fatalf("copy notification = %q", got)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	key := server.relaySettings.key
	peer, err := relay.NewPeer(address, key)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := peer.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(catalog)
	if err != nil || len(catalog.Hosts) != 2 || bytes.Contains(payload, []byte("private-")) || bytes.Contains(payload, []byte("jump-password")) {
		t.Fatalf("unexpected relay catalog: %s (%v)", payload, err)
	}
	if _, err := peer.Open(ctx, "unknown"); !errors.Is(err, relay.ErrHost) {
		t.Fatalf("opening unknown host returned %v", err)
	}
	for _, index := range []int{0, 32} {
		badKey, err := base64.RawURLEncoding.DecodeString(key)
		if err != nil {
			t.Fatal(err)
		}
		badKey[index] ^= 1
		peer, err := relay.NewPeer(address, base64.RawURLEncoding.EncodeToString(badKey))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := peer.List(ctx); !errors.Is(err, relay.ErrKey) {
			t.Fatalf("invalid key returned %v", err)
		}
	}

	client.click(clientContext, "nav-relay")
	client.input("relay-address", address)
	client.input("relay-key", key)
	client.click(clientContext, "relay-connect")
	wait := func(condition func() bool, label string) {
		t.Helper()
		for !condition() {
			select {
			case <-ctx.Done():
				t.Fatalf("%s timed out", label)
			case <-time.After(time.Millisecond):
				frame()
			}
		}
	}
	wait(func() bool { return client.page == "hosts" && client.relayBrowser.visible }, "open relay catalog")
	frame()
	if client.findRelayHost("relay/vnc") == nil {
		t.Fatal("missing relay host")
	}
	for _, id := range []string{"detail-edit", "detail-copy", "detail-delete", "sidebar-add"} {
		if _, hidden := attribute(clientContext, id, "hidden"); !hidden {
			t.Fatalf("%s should be hidden in the read-only relay catalog", id)
		}
	}
	if _, ok := client.root.FindByID("connect:vnc"); ok {
		t.Fatal("local host leaked into the relay list")
	}
	if _, ok := client.root.FindByID("connect:relay/vnc"); ok {
		t.Fatal("relay group should start collapsed")
	}
	client.click(clientContext, "group:"+target.Group)
	frame()
	for i := 0; i < 2; i++ {
		frame()
		row, _ := client.root.FindByID("connect:relay/vnc")
		bounds, ok := row.Bounds()
		if !ok {
			t.Fatal("relay host does not have layout bounds")
		}
		x, y := float64(bounds.X+bounds.Width/2), float64(bounds.Y+bounds.Height/2)
		state.PressMouse(input.MouseLeft, x, y)
		frame()
		state.ReleaseMouse(input.MouseLeft, x, y)
		frame()
		frame()
		if i == 0 && (len(client.tabs) != 0 || client.libraryHost != "relay/vnc" || client.lastRowClick.id != "connect:relay/vnc") {
			t.Fatalf("single click should select the relayed host, selection %q, row %q", client.libraryHost, client.lastRowClick.id)
		}
	}
	if len(client.tabs) != 1 || client.selected != "relay/vnc" || client.client == nil || len(server.tabs) != 0 {
		t.Fatalf("double click did not open a relay tab: page %q, tabs %d, selection %q, last row %+v", client.page, len(client.tabs), client.selected, client.lastRowClick)
	}
	if _, ok := client.root.FindByID("tab:relay/vnc"); !ok {
		t.Fatal("relayed session is missing from the tab strip")
	}
	if useJump {
		wait(func() bool { return client.confirm == "jump-trust" }, "jump host fingerprint on relay client")
		if client.shownJumpKey.fingerprint != jumpFingerprint {
			t.Fatal("wrong jump host fingerprint")
		}
		client.click(clientContext, "confirm-ok")
	}
	wait(func() bool {
		return client.client.Status().Width == 2 && client.client.Status().State == rdpclient.StateConnected
	}, "relayed VNC frame")
	desktop := client.client.(*relayDesktop)
	desktop.mu.Lock()
	pixels := bytes.Clone(desktop.frame.Pix)
	desktop.mu.Unlock()
	if !bytes.Equal(pixels, []byte{255, 0, 0, 255, 0, 255, 0, 255}) {
		t.Fatalf("unexpected relay framebuffer: %v", pixels)
	}

	client.client.SendText("a")
	client.client.SendSequence([]rdpclient.Key{{Scancode: 0x1c}})
	client.client.MouseButton(int(input.MouseRight), true, 1, 0)
	client.client.MouseButton(int(input.MouseRight), false, 1, 0)
	select {
	case <-inputReceived:
	case err := <-targetClosed:
		t.Fatalf("VNC fixture failed: %v", err)
	case <-ctx.Done():
		t.Fatal("VNC fixture did not receive relayed input")
	}
	server.click(serverContext, "setting-relay-action")
	select {
	case err := <-targetClosed:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("target closed with %v", err)
		}
	case <-ctx.Done():
		t.Fatal("stopping the relay did not close the target connection")
	}
	wait(func() bool { return client.client.Status().State == rdpclient.StateClosed }, "end relayed session")
	if server.vault.Settings().Relay.Enabled {
		t.Fatal("relay should stay disabled on restart")
	}
	stopped, cancelStopped := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancelStopped()
	if _, err := peer.List(stopped); !errors.Is(err, relay.ErrConnection) {
		t.Fatalf("listing hosts after stopping the relay returned %v", err)
	}
	server.click(serverContext, "setting-relay-action")
	if server.relaySettings.server == nil || server.relaySettings.key != key {
		t.Fatalf("relay did not restart on the same UDP port with its saved key: %v", server.relaySettings.err)
	}
	if catalog, err := peer.List(ctx); err != nil || len(catalog.Hosts) != 2 {
		t.Fatalf("listing hosts after restarting the relay returned %+v, %v", catalog, err)
	}
	client.click(clientContext, "nav-home")
	frame()
	if _, ok := client.root.FindByID("connect:vnc"); !ok {
		t.Fatal("local library could not be restored")
	}
}
