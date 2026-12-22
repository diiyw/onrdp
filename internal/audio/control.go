package audio

import "sync/atomic"

// Control belongs to a tab and survives reconnects and display switches.
// The UI (or the relay input worker) is the writer. The low bit indicates
// mute and the counter lets readers discard samples across quick toggles.
type Control struct {
	state   atomic.Uint64
	changed chan struct{}
}

func NewControl(muted bool) *Control {
	c := &Control{changed: make(chan struct{}, 1)}
	if muted {
		c.state.Store(1)
	}
	return c
}

func (c *Control) Muted() bool { return c != nil && c.state.Load()&1 != 0 }

func (c *Control) Toggle() {
	c.state.Add(1)
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

func (c *Control) Changed() <-chan struct{} {
	if c == nil {
		return nil
	}
	return c.changed
}
