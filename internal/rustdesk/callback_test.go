//go:build (linux && !android && (amd64 || arm64)) || (darwin && !ios) || (windows && (amd64 || arm64))

package rustdesk

import (
	"context"
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

func TestRustDeskVideoCallback(t *testing.T) {
	// Call through the native function pointer using the Rust v1 Sink signature.
	var sink func(uint64, uintptr, uint32, *byte, uintptr) uint32
	purego.RegisterFunc(&sink, receiveVideo)
	const port = uint64(1<<32 + 1)
	data := byte(42)
	if got := sink(port, 0, videoAVC, &data, 1); got != 0 {
		t.Fatalf("unknown session returned %d, want 0", got)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := newSession(ctx)
	s.video = &sessionVideo{}
	videoSessions.Store(port, s)
	defer videoSessions.Delete(port)
	go func() {
		select {
		case <-s.signal:
			s.events[0].packet.result <- true
		case <-ctx.Done():
		}
	}()
	if got := sink(port, 0, videoAVC, &data, 1); got != 1 {
		t.Fatalf("accepted packet returned %d, want 1", got)
	}
}
