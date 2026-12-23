//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios) || (windows && (amd64 || arm64))

package rustdesk

import (
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"

	"onrdp/internal/rdpclient"
	"onrdp/internal/scrcpy"
)

const (
	videoAVC  = 1
	videoHEVC = 2
)

type videoEvent struct {
	packet  scrcpy.VideoPacket
	forward chan<- scrcpy.VideoPacket
	result  chan bool
}

type sessionVideo struct {
	decoders  *scrcpy.VideoDecoders
	disabled  atomic.Bool
	streaming bool
	hevc      bool
	display   int
	spare     []byte
}

// ForwardVideo is set before Connect. Use the viewer's capabilities, not the
// relay GPU's. Leave unsupported formats to the core's normal pixel events.
func (c *Client) ForwardVideo(packets chan<- scrcpy.VideoPacket, avc, hevc bool) {
	c.forward = packets
	if avc {
		c.videoMask |= videoAVC
	}
	if hevc {
		c.videoMask |= videoHEVC
	}
}

func (c *Client) DisableVideo() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active != nil && c.active.video != nil {
		s := c.active
		if !s.video.disabled.Swap(true) {
			s.mu.Lock()
			s.events = append(s.events, wireEvent{fallback: true})
			s.mu.Unlock()
			s.signalWorker()
		}
	}
}

var videoSessions sync.Map

// Windows requires a pointer-sized callback result. The Rust v1 sink reads
// the low 32 bits, so keep the status limited to 0 and 1.
var receiveVideo = purego.NewCallback(func(port uint64, display uintptr, codec uint32, ptr *byte, n uintptr) uintptr {
	value, ok := videoSessions.Load(port)
	if !ok || (codec != videoAVC && codec != videoHEVC) || display > 65535 || ptr == nil || n == 0 || n > 32<<20 {
		return 0
	}
	s := value.(*session)
	if s.video.disabled.Load() {
		return 0
	}
	// One in-flight packet per native video worker. Never drop a reference
	// frame or keep a borrowed pointer past the return of this callback.
	packet := scrcpy.VideoPacket{Data: slices.Clone(unsafe.Slice(ptr, int(n))), HEVC: codec == videoHEVC}
	e := &videoEvent{packet: packet, result: make(chan bool, 1)}
	s.mu.Lock()
	s.events = append(s.events, wireEvent{display: int(display), packet: e})
	s.mu.Unlock()
	s.signalWorker()
	select {
	case ok := <-e.result:
		if !ok {
			return 0
		}
		// Backpressure belongs to the native video worker. Keep the Go
		// session worker free to process key releases and fallback requests.
		if e.forward != nil {
			select {
			case e.forward <- e.packet:
			case <-s.ctx.Done():
				return 0
			}
		}
		return 1
	case <-s.ctx.Done():
	}
	return 0
})

func (c *Client) attachVideo(core *core, s *session, port uint64) func() {
	v := &sessionVideo{}
	mask := c.videoMask
	if c.forward == nil {
		v.decoders = scrcpy.OpenVideoDecoders()
		if v.decoders.AVC != nil {
			mask |= videoAVC
		}
		if v.decoders.HEVC != nil {
			mask |= videoHEVC
		}
	}
	c.mu.Lock()
	s.video = v
	c.mu.Unlock()
	if mask != 0 {
		videoSessions.Store(port, s)
		if core.video(&s.id[0], port, mask, receiveVideo) == 0 {
			videoSessions.Delete(port)
		}
	}
	return func() {
		videoSessions.Delete(port)
		s.cancel() // release a callback before Rust joins the video worker
		if v.decoders != nil {
			v.decoders.Close()
		}
	}
}

func (c *Client) handleVideo(s *session, e *videoEvent, index int, display displayGeometry) bool {
	packet := &e.packet
	v := s.video
	if v.disabled.Load() {
		return false
	}
	w, h := display.Width, display.Height
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 || w*h > 1<<26 {
		return false
	}
	c.mu.Lock()
	if c.active != s {
		c.mu.Unlock()
		return false
	}
	gen := c.status.Generation
	if !v.streaming || v.display != index || packet.HEVC != v.hevc || c.status.Width != w || c.status.Height != h {
		gen++
	}
	c.mu.Unlock()
	packet.Generation, packet.Width, packet.Height = gen, w, h
	backend := ""
	var pixels []byte
	if v.decoders != nil {
		frame, used, err := v.decoders.Decode(*packet, v.spare)
		if err != nil {
			return false
		}
		if frame.Pix == nil {
			return true
		}
		if frame.Rect.Dx() != w || frame.Rect.Dy() != h {
			return false
		}
		pixels, backend = frame.Pix, used
	}
	c.mu.Lock()
	if c.active != s {
		c.mu.Unlock()
		return false
	}
	v.streaming, v.hevc, v.display = true, packet.HEVC, index
	s.originX, s.originY, s.width, s.height = display.X, display.Y, w, h
	v.spare, s.pixels = s.pixels, pixels
	s.fresh = pixels != nil
	c.status.State, c.status.Width, c.status.Height = rdpclient.StateConnected, w, h
	c.status.Generation, c.status.Decoder = gen, backend
	c.status.Codec = "H.264"
	if packet.HEVC {
		c.status.Codec = "H.265"
	}
	c.mu.Unlock()
	e.forward = c.forward
	c.notify()
	return true
}
