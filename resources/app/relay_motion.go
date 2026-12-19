package app

import (
	"time"

	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/videoencoder"
)

// The relay writer owns the encoder and the comparison framebuffer. Keep
// that framebuffer current during video so a static screen can recover too.
type relayMotion struct {
	open      func(int, int) videoencoder.Encoder
	send      func(uint64, []byte) error
	encoder   videoencoder.Encoder
	sequence  uint64
	lastLarge time.Time
	streak    int
	disabled  bool
}

func (m *relayMotion) stop() {
	if m.encoder != nil {
		m.encoder.Close()
		m.encoder = nil
	}
	m.streak = 0
	m.lastLarge = time.Time{}
}

func (m *relayMotion) wantVideo(now time.Time, changed, width, height int) bool {
	if m.disabled || changed == 0 {
		return false
	}
	if changed*4 >= width*height {
		if now.Sub(m.lastLarge) > 400*time.Millisecond {
			m.streak = 0
		}
		m.streak++
		m.lastLarge = now
	}
	if m.encoder != nil {
		return now.Sub(m.lastLarge) < time.Second
	}
	if m.streak < 3 {
		return false
	}
	m.encoder = m.open(width, height)
	if m.encoder == nil {
		m.disabled = true
		return false
	}
	// Video generations are disjoint from the source's framebuffer generations.
	m.sequence++
	return true
}

func (w *relayFrameWriter) writeMotion(regions []rdpclient.Region, send func(relay.Update) error) (bool, error) {
	m := w.motion
	size := w.previous.Rect.Size()
	changed := 0
	for _, tile := range w.tiles {
		changed += tile.width * tile.height
	}
	if changed == 0 {
		return true, nil
	}
	video := m.wantVideo(time.Now(), changed, size.X, size.Y)
	if !video && m.encoder == nil {
		return false, nil
	}
	for _, r := range regions {
		for y := range r.Height {
			dst := w.previous.PixOffset(r.X, r.Y+y)
			copy(w.previous.Pix[dst:dst+r.Width*4], r.Pixels[y*r.Width*4:])
		}
	}
	if video {
		packet := m.encoder.Encode(w.previous.Pix)
		if len(packet) > 0 {
			return true, m.send((1<<63)|m.sequence, packet)
		}
		m.disabled = true
	}
	return true, w.restoreTiles(send)
}

func (w *relayFrameWriter) restoreTiles(send func(relay.Update) error) error {
	if w.motion == nil || w.motion.encoder == nil {
		return nil
	}
	w.motion.stop()
	// Invalidate the tile comparison base. The viewer may have missed a
	// keyframe or be showing a lossy approximation of the entire desktop.
	old := w.previous
	w.previous = nil
	width, height := old.Rect.Dx(), old.Rect.Dy()
	full := rdpclient.Region{Width: width, Height: height, Pixels: old.Pix}
	return w.writeRegions([]rdpclient.Region{full}, width, height, w.generation, true, send)
}
