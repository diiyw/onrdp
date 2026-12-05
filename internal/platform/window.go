package platform

import (
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/module"
)

// DesktopWindow holds the callbacks shared by the native window and the UI.
// It is bound to the host while that window's modules are being mounted.
type DesktopWindow struct {
	Keyboard         SessionKeyboard
	OpenFullscreen   func(*DesktopWindow)
	Activate         func()
	RequestClose     func()
	SetFrameVisible  func(bool)
	FullscreenAction func() bool
	OnClosed         func(error)
	Session          bool
	closing          bool
}

var mountingWindows = make(map[*module.Host]*DesktopWindow)

func (w *DesktopWindow) Bind(host *module.Host) func() {
	mountingWindows[host] = w
	return func() { delete(mountingWindows, host) }
}

func MountingWindow(host *module.Host) *DesktopWindow { return mountingWindows[host] }

func (w *DesktopWindow) IsSession() bool { return w != nil && w.Session }
func (w *DesktopWindow) Closing() bool   { return w.closing }

func (w *DesktopWindow) Close() {
	if w.closing {
		return
	}
	w.closing = true
	if w.RequestClose != nil {
		w.RequestClose()
	}
}

func (w *DesktopWindow) DidClose(err error) {
	w.Activate, w.RequestClose, w.FullscreenAction = nil, nil, nil
	w.SetFrameVisible = nil
	if callback := w.OnClosed; callback != nil {
		w.OnClosed = nil
		callback(err)
	}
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
