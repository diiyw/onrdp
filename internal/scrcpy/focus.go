package scrcpy

import (
	"bufio"
	"context"
	_ "embed"
	"fmt"
	"image"
	"time"
)

//go:embed appinfo/focus.dex
var focusDEX []byte

// InputFocus returns the caret or the focused editor in video pixels.
func (s *Session) InputFocus() image.Rectangle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.focus
}

// Coalesce changes while an ADB query is in flight. Never block the input
// or video stream on an app that doesn't expose its editor.
func (s *Session) RequestInputFocus() {
	select {
	case s.focusRequests <- nil:
	default:
	}
}

func (s *Session) clearInputFocus() {
	s.mu.Lock()
	changed := !s.focus.Empty()
	s.resetFocusLocked()
	s.mu.Unlock()
	if changed {
		s.wake()
	}
}

func (s *Session) resetFocusLocked() {
	s.focus = image.Rectangle{}
	s.focusEpoch++
}

// A nil request only refreshes the caret. Text is sent over the helper's
// stdin, never as a shell argument or as part of the focus response.
type textCommit struct {
	text   []byte
	result chan bool
}

func (s *Session) commitText(ctx context.Context, text []byte) bool {
	req := &textCommit{text: text, result: make(chan bool, 1)}
	select {
	case <-ctx.Done():
		return true
	case s.focusRequests <- req:
	}
	select {
	case <-ctx.Done():
		return true
	case handled := <-req.result:
		return handled
	}
}

func (t Tools) watchInputFocus(ctx context.Context, target Target, s *Session) {
	var retryAfter time.Time
	for {
		var req *textCommit
		select {
		case <-ctx.Done():
			return
		case req = <-s.focusRequests:
		}
		if time.Now().Before(retryAfter) {
			if req != nil {
				req.result <- false
			}
			continue
		}
		if !t.queryInputFocus(ctx, target, s, req) {
			// Some devices disallow shell automation or already have a
			// UI test running. Keep the tap fallback and avoid a retry loop.
			s.clearInputFocus()
			retryAfter = time.Now().Add(30 * time.Second)
		}
	}
}

// Reuse one temporary shell process during a burst of input. Closing stdin
// releases UiAutomation and removes the DEX even while the mirror stays open.
func (t Tools) queryInputFocus(parent context.Context, target Target, s *Session, req *textCommit) bool {
	defer func() {
		if req != nil {
			req.result <- false
		}
	}()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	const query = `dir=$(mktemp -d /data/local/tmp/onrdp-focus.XXXXXX) || exit 1
trap 'rm -rf "$dir"' EXIT HUP INT TERM
dex="$dir/focus.dex"
head -c %d > "$dex" && chmod 400 "$dex" && CLASSPATH="$dex" app_process / onrdp.InputFocus %d`
	cmd := t.command(ctx, "-s", target.Address, "shell", "-T", fmt.Sprintf(query, len(focusDEX), target.DisplayID))
	in, err := cmd.StdinPipe()
	if err != nil {
		return false
	}
	// Let the remote shell finish its cleanup on display switches too.
	// command's WaitDelay still bounds a stalled ADB connection.
	cmd.Cancel = in.Close
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		in.Close()
		return false
	}
	timeout := time.AfterFunc(3*time.Second, cancel)
	defer func() {
		in.Close()
		timeout.Reset(time.Second)
		cmd.Wait()
		timeout.Stop()
	}()
	if _, err := in.Write(focusDEX); err != nil {
		return false
	}
	lines := bufio.NewScanner(out)
	// Wait for the shell to finish consuming the DEX before writing input.
	if !lines.Scan() || lines.Text() != "ready" {
		return false
	}
	timeout.Stop()
	for {
		if req != nil {
			timeout.Reset(3 * time.Second)
			packet := make([]byte, 5+len(req.text))
			packet[0] = 2
			wire.PutUint32(packet[1:], uint32(len(req.text)))
			copy(packet[5:], req.text)
			if _, err := in.Write(packet); err != nil {
				return false
			}
			// Once sent, replay only on an explicit refusal. Losing the
			// acknowledgement must not duplicate text in a different field.
			ok := lines.Scan()
			timeout.Stop()
			req.result <- !ok || lines.Text() != "unsupported"
			req = nil
			if !ok {
				return false
			}
		}
		// Input and the query use separate ADB connections. Give the app
		// time to apply a tap, text commit or selection change.
		select {
		case <-ctx.Done():
			return false
		case <-time.After(75 * time.Millisecond):
		}
		s.mu.Lock()
		epoch := s.focusEpoch
		s.mu.Unlock()
		timeout.Reset(3 * time.Second)
		if _, err := in.Write([]byte{1}); err != nil || !lines.Scan() {
			return false
		}
		timeout.Stop()
		width, height := s.FrameSize()
		rect := focusRect(lines.Text(), width, height)
		s.mu.Lock()
		changed := epoch == s.focusEpoch && rect != s.focus
		if changed {
			s.focus = rect
		}
		s.mu.Unlock()
		if changed {
			s.wake()
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(8 * time.Second):
			return true
		case req = <-s.focusRequests:
		}
	}
}

func focusRect(line string, width, height int) image.Rectangle {
	var w, h int
	var r image.Rectangle
	if _, err := fmt.Sscan(line, &w, &h, &r.Min.X, &r.Min.Y, &r.Max.X, &r.Max.Y); err != nil ||
		w <= 0 || h <= 0 || w > 65535 || h > 65535 || r.Empty() || !r.In(image.Rect(0, 0, w, h)) ||
		width <= 0 || height <= 0 || (width > height) != (w > h) {
		return image.Rectangle{}
	}
	// The encoder can round or downscale the Android display dimensions.
	x, y := r.Min.X*width/w, r.Min.Y*height/h
	right := max(x+1, r.Max.X*width/w)
	if r.Dx() == 1 {
		right = x + 1
	}
	return image.Rect(x, y, right, max(y+1, r.Max.Y*height/h))
}
