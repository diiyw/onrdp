package audio

import (
	"bytes"
	"io"
	"testing"
)

func TestPlaybackBufferDropsStaleAudio(t *testing.T) {
	control := NewControl(false)
	// Supply the ring directly to exercise the mixer reader without hardware.
	s := &Stream{control: control, buf: make([]byte, 8)}
	s.WritePCM([]byte{1, 2, 3, 4, 5, 6, 7, 8})
	s.WritePCM([]byte{9, 10, 11, 12})
	check := func(want ...byte) {
		t.Helper()
		got := make([]byte, len(want))
		if n, err := s.Read(got); err != nil || n != len(got) || !bytes.Equal(got, want) {
			t.Fatalf("read %v, %d, %v, want %v", got, n, err, want)
		}
	}
	check(5, 6, 7, 8, 9, 10, 11, 12, 0, 0, 0, 0)
	s.WritePCM([]byte{1, 2, 3, 4})
	control.Toggle()
	control.Toggle()
	check(0, 0, 0, 0)
	control.Toggle()
	s.WritePCM([]byte{1, 2, 3, 4})
	check(0, 0, 0, 0)
	control.Toggle()
	s.WritePCM([]byte{5, 6, 7, 8})
	check(5, 6, 7, 8)
	s.Close()
	if _, err := s.Read(make([]byte, 4)); err != io.EOF {
		t.Fatal(err)
	}
}

func TestRelayCopiesBorrowedPCMAndNeverBlocks(t *testing.T) {
	queue := make(chan []byte, 1)
	control := NewControl(true)
	stream := Output{Control: control, Forward: queue}.Open()
	pcm := []byte{1, 2, 3, 4}
	stream.WritePCM(pcm)
	if len(queue) != 0 {
		t.Fatal("muted stream forwarded PCM")
	}
	control.Toggle()
	stream.WritePCM(pcm)
	clear(pcm)
	stream.WritePCM(pcm)
	if got := <-queue; !bytes.Equal(got, []byte{1, 2, 3, 4}) {
		t.Fatal(got)
	}
	stream.Close()
	stream.WritePCM(pcm)
	if len(queue) != 0 {
		t.Fatal("closed stream forwarded PCM")
	}
}
