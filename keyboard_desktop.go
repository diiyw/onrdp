//go:build !android && !ios && !onix_drm

package main

import (
	"runtime"
	"time"

	"github.com/onix-engine/onix/input"
	"onrdp/internal/platform"
)

type keyboardCapture struct {
	session *platform.SessionKeyboard
	focused func() bool
	pointer func() (x, y float32, inside bool)
	grab    func() func()
	wakeAt  func(time.Time)
}

func (k *keyboardCapture) ready() bool {
	if !k.session.Ready() || !k.focused() {
		return false
	}
	x, y, inside := k.pointer()
	return inside && k.session.OverFrame(x, y)
}

type desktopKeyboards struct {
	windows   map[*keyboardCapture]struct{}
	active    *keyboardCapture
	release   func()
	nextCheck time.Time
}

func (d *desktopKeyboards) handler(k *keyboardCapture) func(*input.Dispatch) {
	return func(dispatch *input.Dispatch) {
		switch dispatch.Event.Kind {
		case input.EventMouseMove, input.EventMouseDown, input.EventMouseUp:
			if d.active == k && !k.session.OverFrame(float32(dispatch.Event.X), float32(dispatch.Event.Y)) {
				d.stop()
			}
		case input.EventKeyDown, input.EventKeyUp:
			// Pointer and window focus can change before the next frame.
			d.update()
			if d.active == k {
				key := desktopSessionKey(runtime.GOOS, dispatch.Event.Key)
				k.session.Key(key, dispatch.Event.Kind == input.EventKeyDown)
				dispatch.Consume()
			}
		}
	}
}

// Onix's Windows backend passes these virtual-key codes through unchanged.
// Normalize them before the session looks up the remote scancode.
func desktopSessionKey(goos string, key input.KeyCode) input.KeyCode {
	if goos != "windows" {
		return key
	}
	if key >= 0x60 && key <= 0x69 { // VK_NUMPAD0 through VK_NUMPAD9
		return input.KeyKP0 + (key - 0x60)
	}
	if normalized, ok := windowsSessionKeys[key]; ok {
		return normalized
	}
	return key
}

// OEM punctuation follows the Windows US ANSI virtual-key assignments.
var windowsSessionKeys = map[input.KeyCode]input.KeyCode{
	0x6a: input.KeyKPMultiply,   // VK_MULTIPLY
	0x6b: input.KeyKPAdd,        // VK_ADD
	0x6d: input.KeyKPSubtract,   // VK_SUBTRACT
	0x6e: input.KeyKPDecimal,    // VK_DECIMAL
	0x6f: input.KeyKPDivide,     // VK_DIVIDE
	0xba: input.KeySemicolon,    // VK_OEM_1
	0xbb: input.KeyEqual,        // VK_OEM_PLUS
	0xbc: input.KeyComma,        // VK_OEM_COMMA
	0xbd: input.KeyMinus,        // VK_OEM_MINUS
	0xbe: input.KeyPeriod,       // VK_OEM_PERIOD
	0xbf: input.KeySlash,        // VK_OEM_2
	0xc0: input.KeyGraveAccent,  // VK_OEM_3
	0xdb: input.KeyLeftBracket,  // VK_OEM_4
	0xdc: input.KeyBackslash,    // VK_OEM_5
	0xdd: input.KeyRightBracket, // VK_OEM_6
	0xde: input.KeyApostrophe,   // VK_OEM_7
}

func (d *desktopKeyboards) stop() {
	if d.release != nil {
		d.release()
	}
	d.active.session.Release()
	d.active, d.release = nil, nil
	d.nextCheck = time.Time{}
}

func (d *desktopKeyboards) poll() {
	d.update()
	if d.active == nil || d.active.wakeAt == nil {
		return
	}
	// A move directly outside the client area need not send a motion event
	// to this window. Keep checking even when the remote desktop is idle.
	now := time.Now()
	if !now.Before(d.nextCheck) {
		d.nextCheck = now.Add(25 * time.Millisecond)
		d.active.wakeAt(d.nextCheck)
	}
}

// Run even when the old window is idle or minimized. Release its grab before
// attempting a grab on the newly focused window.
func (d *desktopKeyboards) update() {
	if d.active != nil {
		if d.active.ready() {
			if d.release == nil {
				d.release = d.active.grab()
			}
			return
		}
		d.stop()
	}
	for k := range d.windows {
		if k.ready() {
			d.active, d.release = k, k.grab()
			return
		}
	}
}

func (d *desktopKeyboards) remove(k *keyboardCapture) {
	if k != nil && k == d.active {
		d.stop()
	}
	delete(d.windows, k)
}
