package app

import (
	"bytes"
	"testing"
	"time"

	"onrdp/internal/rdpclient"
	"onrdp/internal/videoencoder"
)

type testEncoder struct {
	frame          []byte
	failed, closed bool
}

func (e *testEncoder) Close() { e.closed = true }
func (e *testEncoder) Encode(b []byte) []byte {
	if e.failed {
		return nil
	}
	e.frame = bytes.Clone(b)
	return []byte{0, 0, 0, 1, 0x65}
}

func TestRelayMotionRecovery(t *testing.T) {
	for _, failure := range []string{"unavailable", "encode", "viewer", "small change", "resize"} {
		t.Run(failure, func(t *testing.T) {
			w := newRelayFrameWriter()
			defer w.compressor.Close()
			const n = 256
			e := &testEncoder{}
			opened, sent := 0, 0
			w.motion = &relayMotion{
				open: func(width, height int) videoencoder.Encoder {
					opened++
					if failure == "unavailable" {
						return nil
					}
					return e
				},
				send: func(gen uint64, data []byte) error {
					if gen != 1<<63|1 || len(data) == 0 {
						t.Fatal("bad packet")
					}
					sent++
					return nil
				},
			}
			defer w.motion.stop()
			viewer := &relayDesktop{}
			r := rdpclient.Region{Width: n, Height: n}
			write := func(region rdpclient.Region, gen uint64) {
				t.Helper()
				if err := w.writeRegions([]rdpclient.Region{region}, n, n, gen, true, viewer.apply); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 4; i++ {
				r.Pixels = bytes.Repeat([]byte{byte(i), 0, 0, 255}, n*n)
				write(r, 1)
			}
			if opened != 1 {
				t.Fatalf("opened %d encoders", opened)
			}
			if failure == "unavailable" {
				if sent != 0 || !bytes.Equal(viewer.frame.Pix, r.Pixels) {
					t.Fatal("missing tile fallback")
				}
				return
			}
			if sent != 1 || !bytes.Equal(e.frame, r.Pixels) {
				t.Fatal("missing full video frame")
			}
			patch := rdpclient.Region{X: 3, Y: 4, Width: 1, Height: 1, Pixels: []byte{255, 0, 0, 255}}
			copy(r.Pixels[(4*n+3)*4:], patch.Pixels)
			switch failure {
			case "encode":
				e.failed = true
				write(patch, 1)
			case "viewer":
				write(patch, 1)
				w.motion.disabled = true
				if err := w.restoreTiles(viewer.apply); err != nil {
					t.Fatal(err)
				}
			case "small change":
				w.motion.lastLarge = time.Now().Add(-2 * time.Second)
				write(patch, 1)
			case "resize":
				write(r, 2)
			}
			if !e.closed || !bytes.Equal(viewer.frame.Pix, r.Pixels) {
				t.Fatal("tile recovery missed damage")
			}
		})
	}
}

func TestDesktopRates(t *testing.T) {
	tab := &connectionTab{status: rdpclient.Snapshot{State: rdpclient.StateConnected, Received: 100}}
	m := &Mod{connectionTab: tab}
	now := time.Now()
	m.updateDesktopRates(now)
	m.rates.frames = 24
	m.status.Received += 4096
	m.updateDesktopRates(now.Add(time.Second))
	if m.rates.label != "24 FPS · ↓ 4.0 KiB/s" {
		t.Fatal(m.rates.label)
	}
	m.updateDesktopRates(now.Add(2 * time.Second))
	if m.rates.label != "0 FPS · ↓ 0.0 KiB/s" {
		t.Fatal(m.rates.label)
	}
	m.status.Received = 0
	m.updateDesktopRates(now.Add(3 * time.Second))
	if m.rates.label != "" {
		t.Fatal("stale rate after reconnect")
	}
}
