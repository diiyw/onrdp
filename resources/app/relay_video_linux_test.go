//go:build linux && !android && (amd64 || arm64)

package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"testing"
	"time"

	"onrdp/internal/relay"
	"onrdp/internal/store"
)

// Exercise the viewer with the packaged decoder even on hosts without an
// encoder. This is a red 64x64 Annex B key frame from videotestsrc.
func TestNativeRelayDesktopFallback(t *testing.T) {
	if os.Getenv("ONRDP_SCRCPY_LIBRARY") == "" {
		t.Skip("requires native FFmpeg decoder")
	}
	keyframe, err := base64.StdEncoding.DecodeString("AAAAAQkQAAAAAWdCwBXaEJsBagwMDUoAAAMAAgAAAwB5HixdQAAAAAFozjyAAAAAAWWIhAaoRigADKLHAAE6GOAANg0nJyddddddddddddeA")
	if err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{"rdp", store.VNC} {
		t.Run(protocol, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			corrupt := make(chan struct{})
			green := bytes.Repeat([]byte{0, 255, 0, 255}, 64*64)
			addr, key := startAndroidRelay(t, relay.Service{Prepare: func(string) (func(context.Context, *relay.Conn), bool) {
				return func(_ context.Context, c *relay.Conn) {
					if !c.SupportsBinaryTiles() || c.SendH264(1<<63|1, keyframe) != nil {
						return
					}
					select {
					case <-ctx.Done():
						return
					case <-corrupt:
					}
					if c.SendH264(1<<63|1, []byte{1, 2, 3}) != nil {
						return
					}
					var input relay.Input
					if c.Receive(&input, relay.MaxPacket) != nil || input.Kind != "video-fallback" {
						return
					}
					_ = c.SendTile(relay.Update{Width: 64, Height: 64, Generation: 1, Frame: &relay.Frame{Width: 64, Height: 64, Data: green}})
					<-ctx.Done()
				}, true
			}})
			peer, err := relay.NewPeer(addr, key)
			if err != nil {
				t.Fatal(err)
			}
			host := relayHost{host: store.Host{Protocol: protocol}, id: "desktop", conn: &relayConnection{peer: peer, ctx: ctx}}
			wake := make(chan struct{}, 1)
			d := openRelayDesktop(&host, func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			}, &jumpKeyPrompt{}, nil)
			defer d.Close()
			for i := 0; i < 2; i++ {
				select {
				case <-wake:
				case <-ctx.Done():
					t.Fatalf("timeout %+v", d.Status())
				}
				regions, w, h, _ := d.Flush()
				if len(regions) != 1 || w != 64 || h != 64 || d.Status().Received == 0 {
					t.Fatalf("unexpected frame %+v", d.Status())
				}
				if i == 0 {
					if regions[0].Pixels[0] < 200 || d.Status().Decoder == "" {
						t.Fatal("missing video")
					}
					close(corrupt)
				} else if !bytes.Equal(regions[0].Pixels, green) || d.Status().Codec != "Raw" {
					t.Fatal("missing tile recovery")
				}
			}
		})
	}
}
