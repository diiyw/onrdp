package scrcpy

import (
	"bytes"
	"testing"

	"onrdp/internal/audio"
)

func TestRawAudio(t *testing.T) {
	queue := make(chan []byte, 2)
	out := audio.Output{Forward: queue}.Open()
	defer out.Close()
	s := &Session{}
	var changes []bool
	s.wake = func() { changes = append(changes, s.AudioAvailable()) }
	for _, header := range []string{"\x00\x00\x00\x00", "opus", "\x00raw"} {
		wire := bytes.NewBufferString(header)
		wire.Write([]byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 4, 1, 2, 3, 4})
		wire.Write([]byte{0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 3, 5, 6, 7})
		s.readAudio(wire, out)
	}
	if len(changes) != 2 || !changes[0] || changes[1] {
		t.Fatalf("audio availability %v", changes)
	}
	if len(queue) != 1 || !bytes.Equal(<-queue, []byte{1, 2, 3, 4}) || s.Received() != 16 {
		t.Fatal("expected only one valid raw audio frame")
	}
}
