package scrcpy

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"onrdp/internal/i18n"
)

type Session struct {
	received       atomic.Uint64
	audioAvailable atomic.Bool
	cancel         context.CancelFunc
	finished       chan struct{}
	wake           func()
	outgoing       chan controlMessage
	clipboard      bool
	mu             sync.Mutex
	decoder        string
	err            error
	done           bool
	pending        bool
	front, spare   []byte
	width, height  int
	clipText       string
	clipPending    bool
	focusRequests  chan *textCommit
	focus          image.Rectangle
	focusEpoch     uint64
}

func (t Tools) Start(target Target, clipboard bool, wake func()) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		cancel: cancel, finished: make(chan struct{}), wake: wake, clipboard: clipboard,
		outgoing: make(chan controlMessage, 64), focusRequests: make(chan *textCommit, 1),
	}
	go func() {
		err := t.stream(ctx, target, s)
		s.mu.Lock()
		if ctx.Err() == nil && err != nil {
			s.err = i18n.NewError("Android 投屏失败：%s", err.Error())
		}
		s.done = true
		s.mu.Unlock()
		cancel()
		s.wake()
		close(s.finished)
	}()
	return s
}

func (s *Session) AudioAvailable() bool { return s.audioAvailable.Load() }
func (s *Session) Received() uint64     { return s.received.Load() }
func (s *Session) Close()               { s.cancel() }
func (s *Session) Wait()                { <-s.finished }
func (s *Session) State() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done, s.err
}

// Frame lends the newest tightly packed RGBA frame until the next Frame call.
// The UI returns its previous buffer so the worker can reuse it.
func (s *Session) Frame(previous []byte) (pixels []byte, width, height int, decoder string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.pending {
		return nil, 0, 0, ""
	}
	pixels, s.front = s.front, previous
	s.pending = false
	return pixels, s.width, s.height, s.decoder
}

func (s *Session) FrameSize() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.width, s.height
}

// Screenshot copies the newest frame. displayed is the last frame borrowed by
// the caller of Frame, used when there is no newer frame waiting.
func (s *Session) Screenshot(displayed []byte) *image.NRGBA {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || s.width <= 0 || s.height <= 0 {
		return nil
	}
	if s.pending {
		displayed = s.front
	}
	return &image.NRGBA{
		Pix: slices.Clone(displayed), Stride: s.width * 4, Rect: image.Rect(0, 0, s.width, s.height),
	}
}

func (s *Session) readVideo(ctx context.Context, r net.Conn, decoder *Decoder, forward chan<- VideoPacket) error {
	// A newly advertised display can accept both sockets before its encoder
	// produces a frame. An established static screen may stay idle indefinitely.
	if err := r.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return err
	}
	firstFrame := true
	var codec [4]byte
	if _, err := io.ReadFull(r, codec[:]); err != nil {
		return err
	}
	if string(codec[:]) != "h264" {
		return fmt.Errorf("unexpected video codec %x", codec)
	}
	var header [12]byte
	var packet []byte
	var prefix, w, h int
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return err
		}
		if header[0]&0x80 != 0 {
			w = int(binary.BigEndian.Uint32(header[4:]))
			h = int(binary.BigEndian.Uint32(header[8:]))
			prefix = 0
			continue
		} // session metadata on rotation or resize
		n := binary.BigEndian.Uint32(header[8:])
		if n == 0 || n > uint32(maxVideoPacket-prefix) {
			return fmt.Errorf("invalid video packet length %d", n)
		}
		size := prefix + int(n)
		if cap(packet) < size {
			next := make([]byte, size)
			copy(next, packet[:prefix])
			packet = next
		} else {
			packet = packet[:size]
		}
		if _, err := io.ReadFull(r, packet[prefix:]); err != nil {
			return err
		}
		s.received.Add(uint64(n) + 12)
		if header[0]&0x40 != 0 {
			prefix = size
			continue
		} // prepend codec configuration to the next access unit
		prefix = 0
		if forward != nil {
			if w <= 0 || h <= 0 || w > 8192 || h > 8192 {
				return fmt.Errorf("invalid video dimensions %dx%d", w, h)
			}
			s.mu.Lock()
			changed := s.width != w || s.height != h
			s.width, s.height = w, h
			s.mu.Unlock()
			// Inter frames depend on preceding packets. Pass ownership in order
			// and allow a display switch to interrupt a blocked handoff.
			select {
			case forward <- VideoPacket{Data: packet, Width: w, Height: h}:
				packet = nil
			case <-ctx.Done():
				return ctx.Err()
			}
			if changed {
				s.wake()
			}
		} else {
			frame, backend, err := decoder.Decode(packet, s.spare)
			if err != nil {
				return err
			}
			if frame.Pix == nil {
				continue
			}
			s.mu.Lock()
			s.front, s.spare = frame.Pix, s.front
			s.width, s.height, s.decoder = frame.Rect.Dx(), frame.Rect.Dy(), backend
			notify := !s.pending
			s.pending = true
			s.mu.Unlock()
			if notify {
				s.wake()
			}
		}
		if firstFrame {
			if err := r.SetReadDeadline(time.Time{}); err != nil {
				return err
			}
			firstFrame = false
		}
	}
}
