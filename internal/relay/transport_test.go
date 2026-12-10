package relay

import (
	"bytes"
	"context"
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
