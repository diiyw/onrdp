// Package audio routes 48 kHz stereo signed 16-bit little-endian PCM to a
// local player or a relay viewer. No audio device is needed on a relay.
package audio

import (
	"io"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/ebitengine/oto/v3"
)

const (
	Rate        = 48000
	FrameBytes  = 4
	MaxPacket   = 24 << 10 // Enough for a 120 ms Opus packet.
	bufferBytes = Rate * FrameBytes / 5
)

type Output struct {
	Control  *Control
	Disabled bool
	Forward  chan<- []byte
}

func (o Output) Open() *Stream {
	if o.Disabled {
		return nil
	}
	return &Stream{forward: o.Forward, control: o.Control}
}

// Oto mixes all sessions into one process-wide output device. Defer opening
// it until the first samples arrive, off the protocol and UI threads.
var device = sync.OnceValue(func() *oto.Context {
	ctx, ready, err := oto.NewContext(&oto.NewContextOptions{
		SampleRate: Rate, ChannelCount: 2, Format: oto.FormatSignedInt16LE,
		BufferSize: 20 * time.Millisecond, ApplicationName: "OnRDP",
	})
	if err == nil {
		<-ready
		err = ctx.Err()
	}
	if err != nil {
		log.Printf("OnRDP audio: %v", err)
		return nil
	}
	return ctx
})

type Stream struct {
	control     *Control
	state       uint64
	forward     chan<- []byte
	mu          sync.Mutex
	player      *oto.Player
	closed      bool
	buf         []byte
	start, used int
}

func (s *Stream) play() {
	ctx := device()
	if ctx == nil {
		return
	}
	p := ctx.NewPlayer(s)
	p.SetBufferSize(Rate * FrameBytes / 50)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.player = p
		p.Play()
	}
}

func (s *Stream) muted() bool {
	if s.control == nil {
		return false
	}
	if state := s.control.state.Load(); s.state != state {
		s.state = state
		s.start, s.used = 0, 0
	}
	return s.state&1 != 0
}

// WritePCM borrows pcm only for this call. Never block the desktop waiting
// for a slow output device or a congested relay.
func (s *Stream) WritePCM(pcm []byte) {
	if s == nil || len(pcm) == 0 || len(pcm)%FrameBytes != 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.muted() {
		return
	}
	if s.forward != nil {
		for len(pcm) > 0 {
			n := min(len(pcm), MaxPacket)
			select {
			case s.forward <- slices.Clone(pcm[:n]):
			default:
				return
			}
			pcm = pcm[n:]
		}
		return
	}
	if s.buf == nil {
		s.buf = make([]byte, bufferBytes)
		go s.play()
	}
	// Drop the oldest samples on overflow to stay close to live playback.
	if len(pcm) > len(s.buf) {
		pcm = pcm[len(pcm)-len(s.buf):]
	}
	end := (s.start + s.used) % len(s.buf)
	n := copy(s.buf[end:], pcm)
	copy(s.buf, pcm[n:])
	s.used += len(pcm)
	if s.used > len(s.buf) {
		s.used = len(s.buf)
		s.start = (end + len(pcm)) % len(s.buf)
	}
}

func (s *Stream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, io.EOF
	}
	if s.muted() {
		clear(p)
		return len(p), nil
	}
	n := min(s.used, len(p))
	if n > 0 {
		k := copy(p[:n], s.buf[s.start:])
		copy(p[k:n], s.buf)
		s.start = (s.start + n) % len(s.buf)
		s.used -= n
	}
	// Keep the mixer running through gaps without blocking other sessions.
	clear(p[n:])
	return len(p), nil
}

func (s *Stream) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	p := s.player
	s.player = nil
	s.mu.Unlock()
	if p != nil {
		p.PauseAndStopReading()
	}
}
