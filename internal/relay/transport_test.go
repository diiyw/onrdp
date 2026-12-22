package relay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestQUICSessionSurvivesPacketLoss(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	id, err := IdentityFromSecret(NewSecret())
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("terminal\n"), 64<<10)
	server, err := Listen("127.0.0.1:0", id, Service{
		Prepare: func(host string) (func(context.Context, *Conn), bool) {
			return func(_ context.Context, conn *Conn) {
				var input Input
				if conn.Receive(&input, MaxPacket) == nil {
					if host == "first" && string(input.Data) == "terminal" {
						input.Data = payload
					}
					_ = conn.Send(Update{Terminal: input.Data, State: "closed"})
				}
			}, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	upstream := server.socket.LocalAddr().(*net.UDPAddr).AddrPort()
	link, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	var interrupted atomic.Bool
	dropped := make(chan struct{}, 1)
	go func() {
		var client netip.AddrPort
		buffer := make([]byte, 64<<10)
		for {
			n, from, err := link.ReadFromUDPAddrPort(buffer)
			if err != nil {
				return
			}
			to := upstream
			if from == upstream {
				if interrupted.Load() {
					select {
					case dropped <- struct{}{}:
					default:
					}
					continue
				}
				to = client
			} else {
				client = from
			}
			_, _ = link.WriteToUDPAddrPort(buffer[:n], to)
		}
	}()

	peer, err := NewPeer(link.LocalAddr().String(), id.Key())
	if err != nil {
		t.Fatal(err)
	}
	first, err := peer.Open(ctx, "first")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	_ = first.stream.SetReadDeadline(time.Now().Add(8 * time.Second))
	interrupted.Store(true)
	if err := first.Send(Input{Data: []byte("terminal")}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-dropped:
	case <-ctx.Done():
		t.Fatal("no packet dropped through the interrupted UDP link")
	}

	direct, err := NewPeer(upstream.String(), id.Key())
	if err != nil {
		t.Fatal(err)
	}
	second, err := direct.Open(ctx, "second")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	_ = second.stream.SetReadDeadline(time.Now().Add(8 * time.Second))
	if err := second.Send(Input{Data: []byte("second")}); err != nil {
		t.Fatal(err)
	}
	var reply Update
	if err := second.Receive(&reply, MaxPacket); err != nil || string(reply.Terminal) != "second" {
		t.Fatalf("second session during interruption: %q, %v", reply.Terminal, err)
	}

	interrupted.Store(false)
	if err := first.Receive(&reply, MaxPacket); err != nil || reply.State != "closed" || !bytes.Equal(reply.Terminal, payload) {
		t.Fatalf("first session after interruption: state %q, %d bytes, %v", reply.State, len(reply.Terminal), err)
	}
	if err := first.Receive(&reply, MaxPacket); !errors.Is(err, io.EOF) {
		t.Fatalf("expected stream FIN after final update, got %v", err)
	}
}

func TestVideoRecordValidation(t *testing.T) {
	for _, test := range []struct {
		name    string
		enabled bool
		size    uint32
	}{
		{"unrequested", false, 1},
		{"empty", true, 0},
		{"oversized", true, maxVideo + 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			header := binary.BigEndian.AppendUint32(nil, h264Flag|test.size)
			c := &Conn{h264: test.enabled, reader: bufio.NewReader(bytes.NewReader(header))}
			if err := c.ReceiveDesktop(&Update{}); !errors.Is(err, errPacket) {
				t.Fatalf("invalid video header: %v", err)
			}
		})
	}
}

func TestDesktopTileNegotiation(t *testing.T) {
	id, err := IdentityFromSecret(NewSecret())
	if err != nil {
		t.Fatal(err)
	}
	server, err := Listen("127.0.0.1:0", id, Service{
		Prepare: func(_ string) (func(context.Context, *Conn), bool) {
			return func(_ context.Context, c *Conn) {
				f := Frame{X: 8, Y: 7, Width: 1, Height: 1, Data: []byte{0, 1, 2, 255}, More: c.SupportsBinaryTiles()}
				u := Update{Width: 25, Height: 31, Generation: 1 << 48, Frame: &f}
				if c.SendTile(u) != nil {
					return
				}
				if c.SupportsBinaryTiles() {
					f.More = false
					f.JPEG = true
					if c.SendTile(u) != nil {
						return
					}
				}
				_ = c.Send(Update{State: "closed"})
			}, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	peer, err := NewPeer(server.socket.LocalAddr().String(), id.Key())
	if err != nil {
		t.Fatal(err)
	}
	for _, binaryTiles := range []bool{false, true} {
		var c *Conn
		if binaryTiles {
			c, err = peer.OpenDesktop(t.Context(), "desktop", false)
		} else {
			c, err = peer.Open(t.Context(), "desktop")
		}
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.stream.SetReadDeadline(time.Now().Add(3 * time.Second))
		var u Update
		if err = c.ReceiveDesktop(&u); err != nil || u.Width != 25 || u.Height != 31 || u.Generation != 1<<48 || u.Frame == nil || u.Frame.X != 8 || u.Frame.Y != 7 || u.Frame.More != binaryTiles || !bytes.Equal(u.Frame.Data, []byte{0, 1, 2, 255}) {
			t.Fatalf("tile (binary=%v): %+v, %v", binaryTiles, u, err)
		}
		if binaryTiles {
			if err = c.ReceiveDesktop(&u); err != nil || u.Frame == nil || !u.Frame.JPEG || u.Frame.More {
				t.Fatalf("JPEG flags: %+v %v", u, err)
			}
		}
		if err = c.ReceiveDesktop(&u); err != nil || u.Frame != nil || u.State != "closed" {
			t.Fatalf("control update after tile: %+v %v", u, err)
		}
		c.Close()
	}
}

func TestVideoCodecNegotiation(t *testing.T) {
	id, err := IdentityFromSecret(NewSecret())
	if err != nil {
		t.Fatal(err)
	}
	server, err := Listen("127.0.0.1:0", id, Service{
		Prepare: func(_ string) (func(context.Context, *Conn), bool) {
			return func(_ context.Context, c *Conn) {
				for _, hevc := range []bool{false, true} {
					if err := c.SendVideo(8, []byte{1, 2, 3}, hevc); err != nil && !errors.Is(err, errPacket) {
						return
					}
				}
				_ = c.Send(Update{State: "closed"})
			}, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	peer, err := NewPeer(server.socket.LocalAddr().String(), id.Key())
	if err != nil {
		t.Fatal(err)
	}
	for _, mask := range []int{0, 1, 2, 3} {
		conn, err := peer.OpenVideo(t.Context(), "desktop", mask&1 != 0, mask&2 != 0)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.stream.SetReadDeadline(time.Now().Add(3 * time.Second))
		var u Update
		for i, hevc := range []bool{false, true} {
			if mask&(1<<i) == 0 {
				continue
			}
			if err = conn.ReceiveDesktop(&u); err != nil || u.Generation != 8 || u.HEVC != hevc || !bytes.Equal(u.Video, []byte{1, 2, 3}) {
				t.Fatalf("mask %d, HEVC %v, update %+v, error %v", mask, hevc, u, err)
			}
		}
		if err = conn.ReceiveDesktop(&u); err != nil || u.Video != nil || u.State != "closed" {
			t.Fatalf("mask %d, update %+v, error %v", mask, u, err)
		}
		conn.Close()
	}
}

func TestDesktopAudioFraming(t *testing.T) {
	pcm := []byte{1, 2, 3, 4}
	for _, tc := range []struct {
		enabled bool
		length  uint32
		valid   bool
	}{
		{true, 4, true}, {false, 4, false}, {true, 0, false}, {true, 3, false}, {true, 1 << 20, false}, {true, tileFlag | 4, false},
	} {
		data := binary.BigEndian.AppendUint32(nil, audioFlag|tc.length)
		data = append(data, pcm...)
		c := Conn{audio: tc.enabled, reader: bufio.NewReader(bytes.NewReader(data))}
		u := Update{Video: []byte{1}}
		err := c.ReceiveDesktop(&u)
		if tc.valid {
			if err != nil || u.WireBytes != 8 || !bytes.Equal(u.Audio, pcm) || u.Video != nil {
				t.Fatalf("update %+v, %v", u, err)
			}
		} else if !errors.Is(err, errPacket) {
			t.Fatalf("invalid packet %+v: %v", tc, err)
		}
	}
}
