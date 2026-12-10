package app

import (
	"slices"
	"sync/atomic"

	"github.com/onix-engine/onix/module"
	"onrdp/internal/platform"
)

type fullscreenSession struct {
	*platform.DesktopWindow
	owner   *Mod
	tab     *connectionTab
	discard bool
}

var pendingFullscreen = make(map[*platform.DesktopWindow]*fullscreenSession)

// The protocol workers can publish a frame while its tab is moving windows.
type renderTarget struct{ callback atomic.Pointer[func()] }

func (t *renderTarget) bind(host *module.Host) {
	if host == nil || host.RequestRender == nil {
		t.callback.Store(nil)
		return
	}
	wake := host.RequestRender
	t.callback.Store(&wake)
}

func (t *renderTarget) wake() {
	if wake := t.callback.Load(); wake != nil {
		(*wake)()
	}
}

func (m *Mod) detachTab() bool {
	tab := m.connectionTab
	if m.page != "rdp" || tab == &m.library || tab.detached != nil || m.confirm != "" {
		return false
	}
	m.releaseMouseCapture()
	window := &platform.DesktopWindow{Session: true}
	detached := &fullscreenSession{DesktopWindow: window, owner: m, tab: tab}
	window.OnClosed = detached.didClose
	pendingFullscreen[window] = detached
	tab.detached = detached
	m.showOtherTab(slices.Index(m.tabs, tab))
	tab.frame.releaseAppIcons()
	tab.frame.releaseTexture()
	m.window.OpenFullscreen(window)
	return true
}

func (m *Mod) showOtherTab(index int) {
	for i := range len(m.tabs) {
		candidate := m.tabs[(index+i)%len(m.tabs)]
		if candidate.detached == nil {
			m.activateTab(candidate)
			return
		}
	}
	m.route("hosts")
}

// Native creation and teardown run between frames. Restore the tab's texture
// only on its owner's next frame, with that window's render device active.
func (w *fullscreenSession) didClose(err error) {
	delete(pendingFullscreen, w.DesktopWindow)
	if w.tab.detached != w {
		return
	}
	m, tab := w.owner, w.tab
	tab.detached = nil
	if w.discard {
		tab.close()
		return
	}
	tab.target.bind(m.host)
	m.resumeTab = tab
	if err != nil {
		m.toast(err)
	}
	tab.target.wake()
}
