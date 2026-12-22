package app

import (
	"image"
	"time"

	"github.com/onix-engine/onix/input"
	"onrdp/internal/rdpclient"
	"onrdp/internal/relay"
	"onrdp/internal/scrcpy"
	"onrdp/internal/store"
)

// The relay session loop owns the active stream and its display navigation.
type relayAndroid struct {
	*mirrorRun
	mirror       *androidMirror
	wake         func()
	clipboard    bool
	subscribed   bool
	sentRevision uint64
	sentFocus    image.Rectangle
	sentApps     map[string]bool
	generation   uint64
	pixels       []byte
	modifiers    map[input.KeyCode]bool
}

func newRelayAndroid(h store.Host, wake func(), cfg rdpclient.Config, video chan<- scrcpy.VideoPacket) (remoteClient, error) {
	mirror, err := newAndroidMirror(h)
	if err != nil {
		return nil, err
	}
	mirror.forwardH264 = video
	mirror.audio = cfg.Audio
	mirror.startRun(cfg.Clipboard, wake)
	return &relayAndroid{mirrorRun: mirror.run, mirror: mirror, clipboard: cfg.Clipboard, wake: wake,
		sentApps: make(map[string]bool), modifiers: make(map[input.KeyCode]bool)}, nil
}

func (a *relayAndroid) Connect(rdpclient.Config) {}
func (a *relayAndroid) ResizeDesktop(int, int)   {}
func (a *relayAndroid) Close()                   { a.mirror.close() }

func (a *relayAndroid) startDisplay(id int) {
	if a.mirror.cancelScan != nil {
		a.mirror.cancelScan()
	}
	a.native.Close()
	a.native.Wait()
	if id != a.display {
		a.mirror.setDisplay(id)
	}
	a.mirror.startRun(a.clipboard, a.wake)
	a.mirrorRun = a.mirror.run
	clear(a.modifiers)
	a.generation++
	a.sentFocus = image.Rectangle{}
	a.wake()
}

func (a *relayAndroid) toolbarInput(event relay.Input) {
	mirror := a.mirror
	switch event.Kind {
	case "android-focus":
		a.native.RequestInputFocus()
	case "android-tabs":
		a.subscribed = true
		a.wake()
	case "android-display":
		d, ok := displayByID(mirror.displays, event.DisplayID)
		if a.subscribed && ok && (d.ID == 0 || d.App != "") {
			mirror.pinned = true
			if d.ID != a.display {
				a.startDisplay(d.ID)
			}
		}
	case "android-close-app":
		d, ok := displayByID(mirror.displays, event.DisplayID)
		if a.subscribed && ok && d.TaskID == event.TaskID && d.App == event.Text {
			mirror.closeApp(d, a.wake)
		}
	case "android-button":
		if code, ok := androidButtonCodes[event.Text]; ok {
			a.native.Key(code, 0, true)
			a.native.Key(code, 0, false)
		}
	}
}

// Task scans and stream retries also run while the device shows a static frame.
func (a *relayAndroid) pollDue(now time.Time) bool {
	m := a.mirror
	scanDue := m.scan == nil && !m.nextScan.IsZero() && !now.Before(m.nextScan)
	retryDue := !m.retryAfter.IsZero() && !now.Before(m.retryAfter)
	return a.subscribed && (scanDue || retryDue)
}

func (a *relayAndroid) syncToolbar(conn *relay.Conn) error {
	mirror := a.mirror
	if !mirror.indexed && mirror.scan == nil && mirror.nextScan.IsZero() {
		if w, _ := a.native.FrameSize(); w > 0 {
			mirror.refreshDisplays(a.wake)
		}
	}
	if next := mirror.pollDisplays(a.wake); next != a.display {
		a.startDisplay(next)
	}
	if done, err := a.native.State(); done && a.display != 0 && mirror.exits[a.display] == nil {
		// Android may destroy an app display before the next task scan.
		switch {
		case !mirror.retryAfter.IsZero():
			if !time.Now().Before(mirror.retryAfter) {
				a.startDisplay(a.display)
			}
		case err != nil && mirror.retries < 2:
			mirror.retries++
			mirror.retryAfter = time.Now().Add(time.Duration(mirror.retries) * time.Second)
			mirror.refreshDisplays(a.wake)
		default:
			mirror.pinned = true
			a.startDisplay(0)
			mirror.refreshDisplays(a.wake)
		}
	}
	mirror.syncAppDetails(a.wake)
	if a.sentRevision == mirror.tabsRevision {
		return nil
	}
	tabs := relay.AndroidTabs{Active: a.display}
	if mirror.exitError != nil {
		tabs.Error = mirror.exitError.Error()
	}
	for _, d := range mirror.displays {
		if d.ID == 0 || d.App != "" {
			tabs.Displays = append(tabs.Displays, relay.AndroidDisplay{ID: d.ID, App: d.App, TaskID: d.TaskID})
		}
	}
	if err := conn.Send(relay.Update{AndroidTabs: &tabs}); err != nil {
		return err
	}
	for pkg, info := range mirror.apps {
		if a.sentApps[pkg] {
			continue
		}
		app := relay.AndroidApp{Package: pkg, Label: info.Label}
		if info.Icon != nil {
			app.Icon = info.Icon.Pix
		}
		if err := conn.Send(relay.Update{AndroidApp: &app}); err != nil {
			return err
		}
		a.sentApps[pkg] = true
	}
	a.sentRevision = mirror.tabsRevision
	return nil
}

// Focus may move even on a static frame. Send geometry only after the
// corresponding frame size and display generation have reached the client.
func (a *relayAndroid) syncInputFocus(conn *relay.Conn) error {
	rect := a.native.InputFocus()
	if rect == a.sentFocus {
		return nil
	}
	a.sentFocus = rect
	return conn.Send(relay.Update{AndroidFocus: &rect, Width: a.width, Height: a.height, Generation: a.generation})
}

func (a *relayAndroid) Status() rdpclient.Snapshot {
	if closed, err := a.native.State(); closed {
		if a.display != 0 && a.subscribed {
			return rdpclient.Snapshot{State: rdpclient.StateConnecting}
		}
		return rdpclient.Snapshot{State: rdpclient.StateClosed, Error: err}
	}
	w, h := a.native.FrameSize()
	if a.mirror.forwardH264 != nil {
		// Only clamp input against a size already sent to the viewer.
		w, h = a.width, a.height
	}
	if w == 0 || h == 0 {
		return rdpclient.Snapshot{State: rdpclient.StateConnecting}
	}
	return rdpclient.Snapshot{State: rdpclient.StateConnected, Width: w, Height: h, AudioAvailable: a.native.AudioAvailable()}
}

func (a *relayAndroid) Flush() ([]rdpclient.Region, int, int, uint64) {
	pixels, w, h, _ := a.native.Frame(a.pixels)
	if pixels == nil {
		return nil, a.width, a.height, a.generation
	}
	a.pixels, a.width, a.height = pixels, w, h
	a.mirror.retries = 0
	return []rdpclient.Region{{Width: w, Height: h, Pixels: pixels}}, w, h, a.generation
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
