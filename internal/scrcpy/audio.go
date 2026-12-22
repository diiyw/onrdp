package scrcpy

import (
	"encoding/binary"
	"io"

	"onrdp/internal/audio"
)

// A disabled stream (codec 0), malformed packet or audio EOF must not
// cancel the video or control workers. Raw audio has no config packets.
func (s *Session) readAudio(r io.Reader, out *audio.Stream) {
	var header [12]byte
	if _, err := io.ReadFull(r, header[:4]); err != nil || string(header[:4]) != "\x00raw" {
		return
	}
	s.audioAvailable.Store(true)
	s.wake()
	defer func() {
		s.audioAvailable.Store(false)
		s.wake()
	}()
	var pcm [4096]byte // scrcpy AudioConfig.MAX_READ_SIZE
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(header[8:])
		if header[0]&0xc0 != 0 || n > uint32(len(pcm)) || n%audio.FrameBytes != 0 {
			return
		}
		if _, err := io.ReadFull(r, pcm[:n]); err != nil {
			return
		}
		s.received.Add(uint64(n) + 12)
		out.WritePCM(pcm[:n])
	}
}
