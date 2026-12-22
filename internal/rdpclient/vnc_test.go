package rdpclient

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestVNCSession(t *testing.T) {
	for _, tc := range []struct {
		name             string
		quality          Quality
		format           []byte
		red, green, blue []byte
		preferRaw        bool
	}{
		{"default", "", []byte{32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0}, []byte{255, 0, 0, 0}, []byte{0, 255, 0, 0}, []byte{0, 0, 255, 0}, false},
		{"smooth", QualitySmooth, []byte{8, 8, 0, 1, 0, 7, 0, 7, 0, 3, 5, 2, 0, 0, 0, 0}, []byte{0xe0}, []byte{0x1c}, []byte{3}, false},
		{"balanced with Raw preference", QualityBalanced, []byte{16, 16, 0, 1, 0, 31, 0, 63, 0, 31, 11, 5, 0, 0, 0, 0}, []byte{0, 0xf8}, []byte{0xe0, 7}, []byte{31, 0}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testVNCSession(t, tc.quality, tc.preferRaw, tc.format, tc.red, tc.green, tc.blue)
		})
	}
}

func testVNCSession(t *testing.T, quality Quality, preferRaw bool, format, red, green, blue []byte) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server := make(chan error, 1)
	updated := make(chan struct{})
	go func() {
		socket, err := listener.Accept()
		if err != nil {
			server <- err
			return
		}
		defer socket.Close()
		_ = socket.SetDeadline(time.Now().Add(5 * time.Second))
		encodings := []byte{2, 0, 0, 7, 0, 0, 0, 1, 0, 0, 0, 7, 0, 0, 0, 16, 0, 0, 0, 5, 0, 0, 0, 0, 255, 255, 255, 33, 255, 255, 254, 253}
		if preferRaw {
			encodings[11], encodings[15], encodings[19], encodings[23] = 0, 7, 16, 5
		}
		server <- runVNCFixture(socket, updated, encodings, format, red, green, blue)
	}()

	wake := make(chan struct{}, 1)
	client := New(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	defer client.Close()
	client.Connect(Config{
		Protocol: ProtocolVNC, Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port,
		Clipboard: true, Quality: quality, VNCPreferRaw: preferRaw,
	})
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	await := func(condition func() bool) {
		t.Helper()
		for !condition() {
			select {
			case <-wake:
			case err := <-server:
				t.Fatalf("VNC fixture ended early: %v", err)
			case <-timer.C:
				t.Fatalf("VNC state: %+v", client.Status())
			}
		}
	}

	var generation uint64
	var pixels [8]byte
	seenFrame, seenClipboard := false, false
	await(func() bool {
		if text, ok := client.TakeClipboard(); ok {
			if text != "café" {
				t.Fatalf("VNC clipboard = %q", text)
			}
			seenClipboard = true
		}
		regions, width, height, gen := client.Flush()
		if width == 2 && height == 1 {
			for _, region := range regions {
				copy(pixels[region.X*4:], region.Pixels)
			}
			generation = gen
			seenFrame = pixels == [8]byte{255, 0, 0, 255, 255, 0, 0, 255}
		}
		return seenFrame && seenClipboard
	})

	client.KeyDown(Key{Scancode: 0x2a}, false)
	client.KeyDown(Key{Scancode: 0x1e}, false)
	client.KeyDown(Key{Scancode: 0x1e}, true)
	client.KeyUp(Key{Scancode: 0x2a})
	client.KeyUp(Key{Scancode: 0x1e}) // Releases keep the keysym from the press.
	client.KeyDown(Escape[0], false)
	client.KeyUp(Escape[0])
	client.MouseButton(1, true, 1, 0)
	client.Wheel(1, 0, 1, false)
	client.MouseButton(1, false, 1, 0)
	client.SetClipboard("café")

	await(func() bool {
		regions, width, height, gen := client.Flush()
		return gen > generation && width == 1 && height == 2 && len(regions) == 1 &&
			bytes.Equal(regions[0].Pixels, []byte{0, 255, 0, 255, 0, 0, 255, 255})
	})
	select {
	case <-updated:
	case err := <-server:
		t.Fatal(err)
	case <-timer.C:
		t.Fatal("server did not receive an incremental update request")
	}
	client.Close()
	select {
	case err := <-server:
		if err != nil {
			t.Fatal(err)
		}
	case <-timer.C:
		t.Fatal("server did not observe cancellation")
	}
}

func TestVNCUpdatePacingKeepsInputResponsive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		socket, peer := net.Pipe()
		defer peer.Close()
		conn := &vncConnection{
			Conn: socket, outgoing: make(chan []byte), writerDone: make(chan struct{}),
			updateRequests: make(chan vncUpdateRequest),
		}
		start := time.Now()
		interval := time.Second / 30
		go conn.writeLoop(start, interval)
		defer func() {
			peer.Close()
			close(conn.outgoing)
			<-conn.writerDone
		}()

		conn.updateRequests <- vncUpdateRequest{width: 2, height: 1, incremental: true}
		input := []byte{4, 1, 0, 0, 0, 0, 0, 'A'}
		conn.outgoing <- input
		got := make([]byte, len(input))
		if _, err := io.ReadFull(peer, got); err != nil || !bytes.Equal(got, input) {
			t.Fatalf("key message = %x, %v", got, err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("key message delayed by %v", elapsed)
		}
		var request [10]byte
		if _, err := io.ReadFull(peer, request[:]); err != nil || request != [10]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 1} {
			t.Fatalf("update request = %x, %v", request, err)
		}
		if elapsed := time.Since(start); elapsed != interval {
			t.Fatalf("update requested after %v, want %v", elapsed, interval)
		}
	})
}

func runVNCFixture(socket net.Conn, updated chan<- struct{}, encodings, format, red, green, blue []byte) error {
	init := []byte{0, 2, 0, 1, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0, 0, 0, 0, 0}
	steps := []struct {
		name string
		send []byte
		want []byte
	}{
		{"protocol version", []byte("RFB 003.008\n"), []byte("RFB 003.008\n")},
		{"no authentication", []byte{1, 1}, []byte{1}},
		{"shared session", []byte{0, 0, 0, 0}, []byte{1}},
		{"pixel format", init, append([]byte{0, 0, 0, 0}, format...)},
		{"encodings", nil, encodings},
		{"initial framebuffer request", nil, []byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 1}},
		{"Hextile followed by CopyRect", bytes.Join([][]byte{{
			0, 0, 0, 2,
			0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 5, 2,
		}, red, {0, 1, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0}}, nil), []byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 1}},
		{"server clipboard and Shift press", []byte{3, 0, 0, 0, 0, 0, 0, 4, 'c', 'a', 'f', 0xe9}, []byte{4, 1, 0, 0, 0, 0, 0xff, 0xe1}},
		{"A press", nil, []byte{4, 1, 0, 0, 0, 0, 0, 'A'}},
		{"A repeat", nil, []byte{4, 1, 0, 0, 0, 0, 0, 'A'}},
		{"Shift release", nil, []byte{4, 0, 0, 0, 0, 0, 0xff, 0xe1}},
		{"A release", nil, []byte{4, 0, 0, 0, 0, 0, 0, 'A'}},
		{"Escape press", nil, []byte{4, 1, 0, 0, 0, 0, 0xff, 0x1b}},
		{"Escape release", nil, []byte{4, 0, 0, 0, 0, 0, 0xff, 0x1b}},
		{"right mouse button press", nil, []byte{5, 4, 0, 1, 0, 0}},
		{"wheel maintains held button", nil, []byte{5, 12, 0, 1, 0, 0, 5, 4, 0, 1, 0, 0}},
		{"right mouse button release", nil, []byte{5, 0, 0, 1, 0, 0}},
		{"client clipboard", nil, []byte{6, 0, 0, 0, 0, 0, 0, 4, 'c', 'a', 'f', 0xe9}},
		{"DesktopSize triggers full refresh", []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 2, 255, 255, 255, 33}, []byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 2}},
		{"Raw update after resize", bytes.Join([][]byte{{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 2, 0, 0, 0, 0}, green, blue}, nil), []byte{3, 1, 0, 0, 0, 0, 0, 1, 0, 2}},
	}
	for _, step := range steps {
		if len(step.send) > 0 {
			if _, err := socket.Write(step.send); err != nil {
				return fmt.Errorf("%s: %w", step.name, err)
			}
		}
		got := make([]byte, len(step.want))
		if _, err := io.ReadFull(socket, got); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
		if !bytes.Equal(got, step.want) {
			return fmt.Errorf("%s: got %x, want %x", step.name, got, step.want)
		}
	}
	close(updated)
	var tail [1]byte
	if n, err := socket.Read(tail[:]); n != 0 || err != io.EOF {
		return fmt.Errorf("expected disconnect, read %d bytes with %v", n, err)
	}
	return nil
}
