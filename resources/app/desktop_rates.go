package app

import (
	"fmt"
	"time"

	"onrdp/internal/rdpclient"
)

// Count displayed updates, not individual RFB rectangles or QUIC tiles.
// Each tab has an independent transport counter and sampling interval.
type desktopRates struct {
	start  time.Time
	bytes  uint64
	frames int
	label  string
}

func (m *Mod) updateDesktopRates(now time.Time) {
	r := &m.rates
	if m.status.State != rdpclient.StateConnected || m.ssh != nil {
		*r = desktopRates{}
		return
	}
	elapsed := now.Sub(r.start)
	if r.start.IsZero() || m.status.Received < r.bytes || elapsed > 3*time.Second {
		*r = desktopRates{start: now, bytes: m.status.Received}
	} else if elapsed >= time.Second {
		speed := m.status.Speed
		if speed == "" {
			speed = fmt.Sprintf("%.1f KiB/s", float64(m.status.Received-r.bytes)/1024/elapsed.Seconds())
		}
		label := fmt.Sprintf("%.0f FPS · ↓ %s", float64(r.frames)/elapsed.Seconds(), speed)
		if r.label != label {
			r.label = label
			m.dirty = true
		}
		r.start, r.bytes, r.frames = now, m.status.Received, 0
	}
	if m.toolbar.info && !m.toolbar.collapsed && m.host != nil && m.host.WakeAt != nil {
		m.host.WakeAt(r.start.Add(time.Second))
	}
}
