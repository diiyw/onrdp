//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios)

package rustdesk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"onrdp/internal/rdpclient"
	"onrdp/internal/scrcpy"
)

// 64x64 solid color intra frames from GStreamer's videotestsrc. Encoder
// identification SEI was removed from the two Annex B streams.
const (
	keyAVC  = "AAAAAQkQAAAAAWdCwBXaEJsBagwMDUoAAAMAAgAAAwB5HixdQAAAAAFozjyAAAAAAWWIhAaoRigADKLHAAE6GOAANg0nJyddddddddddddeA"
	keyHEVC = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAP7oCQAAAAAFCAQEBYAAAAwCQAAADAAADAD+gIIEFlukpML/8AAQABagwMDAgAAADACAAAAMDwQAAAAFEAcBxgRIAAAABKAGsGuDv3jP+8ZT///lst5D+nFYAvNgo8/g="
	keyVP8  = "0AMAnQEqQABAAABHCIWFiIWEiAICAnWqA/gD+gIHGkZGAXDHSEvEAP7xcg//JB68nn5/5IR//Znm3/yZf/ZbAA=="
)

func TestRustDeskVideoForwarding(t *testing.T) {
	s := newSession(context.Background())
	defer s.cancel()
	c := New(nil, Network{}, VideoQuality{})
	c.active = s
	ch := make(chan scrcpy.VideoPacket, 1)
	c.ForwardVideo(ch, true, true)
	core := &core{video: func(_ *byte, _ uint64, mask uint32, _ uintptr) uint32 {
		if mask != videoAVC|videoHEVC {
			t.Fatalf("mask %d", mask)
		}
		return 1
	}}
	defer c.attachVideo(core, s, 123)()
	display := displayGeometry{Width: 64, Height: 64}
	for i, want := range []uint64{1, 1, 2} {
		packet := scrcpy.VideoPacket{Data: []byte{1, 2}, HEVC: i == 2}
		e := &videoEvent{packet: packet}
		if !c.handleVideo(s, e, 0, display) || e.forward != ch {
			t.Fatal("packet rejected")
		}
		got := e.packet
		if got.Generation != want || got.HEVC != packet.HEVC || !bytes.Equal(got.Data, packet.Data) || c.Screenshot() != nil {
			t.Fatalf("forwarded %+v", got)
		}
	}
	c.DisableVideo()
	c.DisableVideo()
	if c.handleVideo(s, &videoEvent{}, 0, display) || len(s.events) != 1 || !s.events[0].fallback {
		t.Fatal("expected a single fallback")
	}
}

// Minimal loopback peer for the pinned message.proto and BytesCodec framing.
func rdField(n protowire.Number, data []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, n, protowire.BytesType), data)
}

func rdWrite(t *testing.T, conn net.Conn, msg []byte) {
	t.Helper()
	header := binary.LittleEndian.AppendUint32(nil, uint32(len(msg)<<2)|3)
	if _, err := conn.Write(append(header, msg...)); err != nil {
		t.Fatal(err)
	}
}

func rdVideo(t *testing.T, conn net.Conn, codec protowire.Number, key string) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		t.Fatal(err)
	}
	frame := append(rdField(1, data), 16, 1)
	rdWrite(t, conn, rdField(6, rdField(codec, rdField(1, frame))))
	return data
}

func rdRead(t *testing.T, conn net.Conn) []byte {
	t.Helper()
	var header [4]byte
	if _, err := io.ReadFull(conn, header[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, header[1:1+(header[0]&3)]); err != nil {
		t.Fatal(err)
	}
	n := binary.LittleEndian.Uint32(header[:]) >> 2
	if n > 1<<20 {
		t.Fatal("oversize control packet")
	}
	msg := make([]byte, n)
	if _, err := io.ReadFull(conn, msg); err != nil {
		t.Fatal(err)
	}

	return msg
}

// Inspect the actual login and renegotiation options sent on the wire.
func rdCheckCodecs(t *testing.T, conn net.Conn, enabled bool) {
	t.Helper()
	path := []protowire.Number{7, 6, 10} // LoginRequest.option.supported_decoding
	if !enabled {
		path = []protowire.Number{19, 7, 10} // Misc.option.supported_decoding
	}
	for {
		msg := rdRead(t, conn)
		for _, field := range path {
			msg = rdChild(msg, field)
		}
		if len(msg) == 0 {
			continue
		}
		for _, codec := range []protowire.Number{2, 3} {
			if bytes.Equal(rdChild(msg, codec), []byte{1}) != enabled {
				t.Fatalf("unexpected supported codecs %x", msg)
			}
		}
		return
	}
}

func rdChild(data []byte, field protowire.Number) []byte {
	for len(data) > 0 {
		n, typ, k := protowire.ConsumeTag(data)
		if k < 0 {
			return nil
		}
		data = data[k:]
		if n == field && typ == protowire.BytesType {
			b, _ := protowire.ConsumeBytes(data)
			return b
		}
		k = protowire.ConsumeFieldValue(n, typ, data)
		if k < 0 {
			return nil
		}
		if n == field && typ == protowire.VarintType {
			return data[:k]
		}
		data = data[k:]
	}
	return nil
}

func TestNativeRustDeskVideo(t *testing.T) {
	if os.Getenv("ONRDP_RUSTDESK_LIB") == "" || os.Getenv("ONRDP_SCRCPY_LIBRARY") == "" {
		t.Skip("requires both native video libraries")
	}
	for _, mode := range []string{"decode", "forward"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			deadline := time.Now().Add(10 * time.Second)
			listener.SetDeadline(deadline)
			wake := make(chan struct{}, 1)
			c := New(func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			}, Network{}, VideoQuality{})
			defer c.Close()
			packets := make(chan scrcpy.VideoPacket, 1)
			if mode == "forward" {
				c.ForwardVideo(packets, true, true)
			}
			c.Connect(rdpclient.Config{Host: listener.Addr().String(), Password: "test"})
			conn, err := listener.Accept()
			if err != nil {
				t.Fatalf("accept %v, status %+v", err, c.Status())
			}
			defer conn.Close()
			conn.SetDeadline(deadline)
			rdWrite(t, conn, rdField(9, append(rdField(1, []byte("local")), rdField(2, []byte("fixture"))...)))
			rdCheckCodecs(t, conn, true)
			pi := append(rdField(3, []byte("Linux")), rdField(4, []byte{24, 64, 32, 64, 48, 1})...)
			pi = append(pi, rdField(7, []byte("1.5.3"))...)
			rdWrite(t, conn, rdField(8, rdField(2, pi)))
			waitFrame := func(video bool) {
				t.Helper()
				for {
					select {
					case <-wake:
						status := c.Status()
						if status.Error != nil {
							t.Fatal(status.Error)
						}
						regions, w, h, _ := c.Flush()
						if len(regions) == 0 {
							continue
						}
						if w != 64 || h != 64 || (status.Decoder != "") != video {
							t.Fatalf("frame %+v", status)
						}
						pix := regions[0].Pixels
						if (video && pix[0] < 200) || (!video && pix[1] < 200) {
							t.Fatalf("unexpected color %v", pix[:4])
						}
						t.Logf("frame %dx%d, decoder %q", w, h, status.Decoder)
						return
					case <-time.After(time.Until(deadline)):
						t.Fatalf("timeout %+v", c.Status())
					}
				}
			}
			for i, key := range []string{keyAVC, keyHEVC} {
				want := rdVideo(t, conn, protowire.Number(10+i), key)
				if mode == "decode" {
					waitFrame(true)
					continue
				}
				select {
				case got := <-packets:
					if !bytes.Equal(want, got.Data) || got.HEVC != (i == 1) {
						t.Fatal("encoded packet changed")
					}
				case <-time.After(time.Until(deadline)):
					t.Fatalf("packet timeout %+v", c.Status())
				}
			}
			if mode == "forward" {
				c.DisableVideo()
			} else {
				rdVideo(t, conn, 10, "AQID")
			}
			// Require a codec update before sending a VP8 fallback frame.
			rdCheckCodecs(t, conn, false)
			rdVideo(t, conn, 12, keyVP8)
			waitFrame(false)
		})
	}
}
