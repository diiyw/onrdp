package platform

import (
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"

	"onrdp/internal/rdpclient"
	"onrdp/internal/store"
)

// DesktopWindow is shared by a native window and the launcher on the UI thread.
type DesktopWindow struct {
	ID           string
	Host         store.Host // Session metadata, with the password cleared.
	State        rdpclient.State
	Keyboard     SessionKeyboard
	Decoder      string
	Err          error
	OpenSession  func(*DesktopWindow)
	Activate     func()
	Center       func()
	FitFrame     func(width, height int, center bool) bool
	Minimized    func() bool
	ReadFrame    func(refresh bool) SessionFrame
	OnChange     func()
	OnClosed     func(error)
	PendingTheme *bool
	Closing      bool
	native       *module.Host
}

// SessionFrame borrows a session's RGBA framebuffer on the UI thread.
// Pixels are valid until the session's next update.
type SessionFrame struct {
	Pixels        []byte
	Width, Height int
	Revision      uint64
}

// SessionKeyboard ties native keyboard capture to the remote image.
// All callbacks run on the window thread.
type SessionKeyboard struct {
	Active    func() bool
	Blur      func()
	Ready     func() bool
	Key       func(input.KeyCode, bool)
	Release   func()
	OverFrame func(x, y float32) bool
}

// The generated registry constructs each module. Bind its window by host while
// the module mounts, then let the module retain the binding for its lifetime.
var mountingWindows = make(map[*module.Host]*DesktopWindow)

func (w *DesktopWindow) Bind(host *module.Host) func() {
	mountingWindows[host] = w
	w.native = host
	return func() { delete(mountingWindows, host) }
}

func WindowFor(host *module.Host) *DesktopWindow { return mountingWindows[host] }

func (w *DesktopWindow) SetTheme(dark bool) {
	w.PendingTheme = &dark
	if w.native != nil {
		w.native.RequestRender()
	}
}

func (w *DesktopWindow) Close() {
	if w.Closing {
		return
	}
	w.Closing = true
	if w.native != nil {
		w.native.RequestClose()
	}
}

func (w *DesktopWindow) DidClose(err error) {
	w.native = nil
	w.Keyboard = SessionKeyboard{}
	w.Activate = nil
	w.Center = nil
	w.FitFrame = nil
	w.Minimized, w.ReadFrame = nil, nil
	if w.OnClosed != nil {
		w.OnClosed(err)
	}
	w.OnChange, w.OnClosed = nil, nil
}
