package app

import (
	"github.com/onix-engine/onix/input"
	"onrdp/internal/rdpclient"
	"onrdp/internal/scrcpy"
	"onrdp/internal/store"
)

// A relayed Android session mirrors the device's main display. It uses the
// same touch and button mapping as a local Android tab.
type relayAndroid struct {
	mirrorRun
	pixels    []byte
	modifiers map[input.KeyCode]bool
}

func newRelayAndroid(h store.Host, wake func(), clipboard bool) (remoteClient, error) {
	tools, err := scrcpy.Resolve()
	if err != nil {
		return nil, err
	}
	target := scrcpy.Target{Address: h.Address, Wireless: h.Wireless, Video: h.AndroidVideo}
	session := tools.Start(target, clipboard, wake)
	return &relayAndroid{mirrorRun: mirrorRun{native: session}, modifiers: make(map[input.KeyCode]bool)}, nil
}

func (a *relayAndroid) Connect(rdpclient.Config) {}
func (a *relayAndroid) ResizeDesktop(int, int)   {}
func (a *relayAndroid) Close()                   { a.native.Close() }

func (a *relayAndroid) Status() rdpclient.Snapshot {
	if closed, err := a.native.State(); closed {
		return rdpclient.Snapshot{State: rdpclient.StateClosed, Error: err}
	}
	w, h := a.native.FrameSize()
	if w == 0 || h == 0 {
		return rdpclient.Snapshot{State: rdpclient.StateConnecting}
	}
	return rdpclient.Snapshot{State: rdpclient.StateConnected, Width: w, Height: h}
}

func (a *relayAndroid) Flush() ([]rdpclient.Region, int, int, uint64) {
	pixels, w, h, _ := a.native.Frame(a.pixels)
	if pixels == nil {
		return nil, a.width, a.height, 0
	}
	a.pixels, a.width, a.height = pixels, w, h
	return []rdpclient.Region{{Width: w, Height: h, Pixels: pixels}}, w, h, 0
}

var relayAndroidScancodes = func() map[rdpclient.Key]input.KeyCode {
	keys := make(map[rdpclient.Key]input.KeyCode)
	for _, code := range rdpclient.Keycodes() {
		key, _ := rdpclient.Scancode(code)
		keys[key] = code
	}
	return keys
}()

func (a *relayAndroid) key(key rdpclient.Key, down bool) {
	code := relayAndroidScancodes[key]
	switch code {
	case input.KeyLeftShift, input.KeyRightShift, input.KeyLeftAlt, input.KeyRightAlt,
		input.KeyLeftControl, input.KeyRightControl, input.KeyLeftSuper, input.KeyRightSuper:
		a.modifiers[code] = down
	}
	var meta uint32
	if a.modifiers[input.KeyLeftShift] || a.modifiers[input.KeyRightShift] {
		meta |= 1
	}
	if a.modifiers[input.KeyLeftAlt] || a.modifiers[input.KeyRightAlt] {
		meta |= 2
	}
	if a.modifiers[input.KeyLeftControl] || a.modifiers[input.KeyRightControl] ||
		a.modifiers[input.KeyLeftSuper] || a.modifiers[input.KeyRightSuper] {
		meta |= 0x1000
	}
	if android := androidChordKey(code); android != 0 {
		a.native.Key(android, meta, down)
		return
	}
	if android := relayAndroidPunctuation[code]; android != 0 {
		a.native.Key(android, meta, down)
	}
}

var relayAndroidPunctuation = map[input.KeyCode]uint32{
	input.KeyComma: 55, input.KeyPeriod: 56, input.KeyGraveAccent: 68, input.KeyMinus: 69,
	input.KeyEqual: 70, input.KeyLeftBracket: 71, input.KeyRightBracket: 72, input.KeyBackslash: 73,
	input.KeySemicolon: 74, input.KeyApostrophe: 75, input.KeySlash: 76,
}

func (a *relayAndroid) KeyDown(key rdpclient.Key, _ bool) { a.key(key, true) }
func (a *relayAndroid) KeyUp(key rdpclient.Key)           { a.key(key, false) }

func (a *relayAndroid) SendSequence(keys []rdpclient.Key) {
	for _, key := range keys {
		a.KeyDown(key, false)
	}
	for i := len(keys) - 1; i >= 0; i-- {
		a.KeyUp(keys[i])
	}
}

func (a *relayAndroid) SendText(text string)          { a.native.TypeText(text) }
func (a *relayAndroid) SetClipboard(text string)      { a.native.SetClipboard(text) }
func (a *relayAndroid) TakeClipboard() (string, bool) { return a.native.TakeClipboard() }
