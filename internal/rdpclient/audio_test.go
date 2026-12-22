package rdpclient

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"onrdp/internal/audio"
)

func TestRDPSoundConvertsRateChannelsAndVolume(t *testing.T) {
	queue := make(chan []byte, 2)
	a := rdpAudio{output: audio.Output{Forward: queue}.Open()}
	defer a.output.Close()
	a.play(bytes.Repeat([]byte{192}, 220), 44100, 1, 8, 0xffff)
	a.play(bytes.Repeat([]byte{192}, 221), 44100, 1, 8, 0xffff)
	if len(queue) != 2 {
		t.Fatal("expected one packet per wave")
	}
	pcm := append(<-queue, (<-queue)...)
	if len(pcm) != 480*4 {
		t.Fatal(len(pcm))
	}
	for i := 0; i < len(pcm); i += 4 {
		if binary.LittleEndian.Uint32(pcm[i:]) != 0x00004000 {
			t.Fatalf("frame %d: %x", i/4, pcm[i:i+4])
		}
	}
	a.play([]byte{1, 2, 3, 4}, 48000, 2, 16, 0xffffffff)
	a.play([]byte{255, 1, 2, 0, 3, 4}, 48000, 2, 24, 0xffffffff)
	if len(queue) != 2 {
		t.Fatal("missing stereo PCM")
	}
	for range 2 {
		if got := <-queue; !bytes.Equal(got, []byte{1, 2, 3, 4}) {
			t.Fatal(got)
		}
	}
}

func TestVNCAudioNegotiation(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	server.SetDeadline(time.Now().Add(3 * time.Second))
	queue := make(chan []byte, 1)
	c := &vncConnection{Conn: client, reader: bufio.NewReader(client), audio: audio.Output{Forward: queue}.Open()}
	defer c.audio.Close()
	s := newVNCSession(New(nil))
	defer s.Close()
	s.owner.rdp = s
	s.resizeFrame(2, 1)
	done := make(chan error, 1)
	go func() { done <- s.receive(c) }()
	// The audio pseudo-rectangle may have no pixel area.
	if _, err := server.Write([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 255, 255, 254, 253}); err != nil {
		t.Fatal(err)
	}
	want := []byte{255, 1, 0, 2, 3, 2, 0, 0, 0xbb, 0x80, 255, 1, 0, 0, 3, 1, 0, 0, 0, 0, 0, 2, 0, 1}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(server, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("negotiation %x, %v", got, err)
	}
	if !s.owner.Status().AudioAvailable {
		t.Fatal("QEMU audio not exposed after acknowledgement")
	}
	if _, err := server.Write([]byte{255, 1, 0, 1, 255, 1, 0, 2, 0, 0, 0, 4, 1, 2, 3, 4, 255, 1, 0, 0}); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if err := <-done; err != io.EOF {
		t.Fatal(err)
	}
	select {
	case pcm := <-queue:
		if !bytes.Equal(pcm, []byte{1, 2, 3, 4}) {
			t.Fatal(pcm)
		}
	default:
		t.Fatal("missing VNC audio")
	}
}
