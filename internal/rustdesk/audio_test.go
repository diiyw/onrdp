//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios)

package rustdesk

import (
	"bytes"
	"net"
	"os"
	"testing"
	"time"

	"onrdp/internal/audio"
	"onrdp/internal/rdpclient"
)

func TestRustDeskRelayNeverPlaysOnStockCore(t *testing.T) {
	s := newSession(t.Context())
	defer s.cancel()
	enabled, stop := s.attachAudio(&core{}, 1, audio.Output{Forward: make(chan []byte, 1)})
	defer stop()
	if enabled {
		t.Fatal("stock core enabled playback on relay")
	}
}

func TestNativeRustDeskAudio(t *testing.T) {
	if os.Getenv("ONRDP_RUSTDESK_LIB") == "" {
		t.Skip("requires native RustDesk core")
	}
	core, err := loadCore()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline := time.Now().Add(10 * time.Second)
	listener.SetDeadline(deadline)
	c := New(nil, Network{}, VideoQuality{})
	defer c.Close()
	control := audio.NewControl(false)
	out := audio.Output{Control: control}
	pcm := make(chan []byte, 1)
	if core.audio != nil {
		out.Forward = pcm
	}
	c.Connect(rdpclient.Config{Host: listener.Addr().String(), Password: "test", Audio: out})
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(deadline)
	rdWrite(t, conn, rdField(9, append(rdField(1, []byte("local")), rdField(2, []byte("fixture"))...)))
	for {
		login := rdChild(rdRead(t, conn), 7)
		if len(login) == 0 {
			continue
		}
		if bytes.Equal(rdChild(rdChild(login, 6), 7), []byte{2}) {
			t.Fatal("login disabled audio")
		}
		break
	}
	pi := append(rdField(3, []byte("Linux")), rdField(4, []byte{24, 64, 32, 64, 48, 1})...)
	rdWrite(t, conn, rdField(8, rdField(2, append(pi, rdField(7, []byte("1.5.3"))...))))
	for _, want := range []byte{2, 1} {
		control.Toggle()
		for {
			got := rdChild(rdChild(rdChild(rdRead(t, conn), 19), 7), 7)
			if len(got) == 0 {
				continue
			}
			if got[0] != want {
				t.Fatalf("disable_audio = %d, want %d", got[0], want)
			}
			break
		}
	}
	if core.audio != nil {
		// 48 kHz stereo format and a 20 ms Opus silence packet.
		rdWrite(t, conn, rdField(19, rdField(8, []byte{8, 0x80, 0xf7, 2, 16, 2})))
		rdWrite(t, conn, rdField(11, rdField(1, []byte{0xf8, 0xff, 0xfe})))
		select {
		case got := <-pcm:
			if len(got) != 960*4 {
				t.Fatalf("PCM size %d", len(got))
			}
		case <-time.After(time.Until(deadline)):
			t.Fatal("missing RustDesk relay audio")
		}
	}
}
