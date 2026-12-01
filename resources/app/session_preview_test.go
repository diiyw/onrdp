package app

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/onix-engine/onix/module"
	"onrdp/internal/platform"
	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

func TestSessionGridKeepsIndependentLivePreviews(t *testing.T) {
	for _, width := range []int{420, 1024} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			host := &module.Host{RequestRender: func() {}}
			launcher := &platform.DesktopWindow{OpenSession: func(*platform.DesktopWindow) {}}
			defer launcher.Bind(host)()
			c, m, _, _ := mountRuntimeWorldSizeWithHost(t, width, 700, host)
			red, blue, green := []byte{255, 0, 0, 255}, []byte{0, 0, 255, 255}, []byte{0, 255, 0, 255}
			first := platform.SessionFrame{Pixels: bytes.Repeat(red, 800*400), Width: 800, Height: 400, Revision: 1}
			second := platform.SessionFrame{Pixels: bytes.Repeat(blue, 2*4), Width: 2, Height: 4, Revision: 1}
			for _, id := range []string{"first", "second"} {
				m.openSessionWindow(store.Host{ID: id, Name: id})
			}
			a, b := m.sessionWindows[0], m.sessionWindows[1]
			a.State, b.State = rdpclient.StateConnected, rdpclient.StateConnected
			a.ReadFrame = func(bool) platform.SessionFrame { return first }
			b.ReadFrame = func(bool) platform.SessionFrame { return second }
			m.route("sessions")
			tick := func() {
				t.Helper()
				m.nextPreview = time.Time{}
				if err := m.Update(c, module.Tick{}); err != nil {
					t.Fatal(err)
				}
				if err := c.Content().SyncHTML(); err != nil {
					t.Fatal(err)
				}
			}
			tick()
			aPreview, bPreview := m.frame.previews[a.ID], m.frame.previews[b.ID]
			if aPreview == nil || bPreview == nil || aPreview.texture == bPreview.texture ||
				!bytes.Equal(aPreview.buffer[:4], red) || !bytes.Equal(bPreview.buffer[:4], blue) {
				t.Fatal("live frames did not reach separate session previews")
			}
			if aPreview.width != 512 || aPreview.height != 256 || bPreview.width != 2 || bPreview.height != 4 {
				t.Fatal("preview scaling did not preserve shape or limit the larger frame")
			}
			firstImage, _ := m.root.FindByID("preview:" + a.ID)
			secondImage, _ := m.root.FindByID("preview:" + b.ID)
			firstBounds, firstVisible := firstImage.Bounds()
			secondBounds, secondVisible := secondImage.Bounds()
			if !firstVisible || !secondVisible {
				t.Fatal("the session grid did not lay out both preview images")
			}
			if width == 420 && secondBounds.Y < firstBounds.Y+firstBounds.Height ||
				width == 1024 && (secondBounds.X < firstBounds.X+firstBounds.Width || secondBounds.Y != firstBounds.Y) {
				t.Fatalf("unexpected grid layout at width %d: first %+v, second %+v", width, firstBounds, secondBounds)
			}
			aTexture := aPreview.texture
			copy(first.Pixels[:4], green)
			first.Revision++
			tick()
			if aPreview.texture != aTexture || !bytes.Equal(aPreview.buffer[:4], green) || !bytes.Equal(bPreview.buffer[:4], blue) {
				t.Fatal("a frame update changed the first texture identity or affected the second preview")
			}
			a.DidClose(nil)
			tick()
			if m.frame.previews[a.ID] != nil || aPreview.texture != nil || m.frame.previews[b.ID] != bPreview {
				t.Fatal("closing a session failed to release only its preview")
			}
		})
	}
}
