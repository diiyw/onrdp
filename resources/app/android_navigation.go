package app

import (
	"context"
	"slices"
	"time"

	"onrdp/internal/scrcpy"
)

func displayByID(displays []scrcpy.Display, id int) (scrcpy.Display, bool) {
	for _, d := range displays {
		if d.ID == id {
			return d, true
		}
	}
	return scrcpy.Display{}, false
}

type androidAppExit struct {
	target scrcpy.Display
	result chan error
	cancel context.CancelFunc
}

func (mirror *androidMirror) closeApp(target scrcpy.Display, wake func()) {
	if mirror == nil || target.ID == 0 || target.TaskID <= 0 || target.App == "" || mirror.exits[target.ID] != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	exit := &androidAppExit{target: target, result: make(chan error, 1), cancel: cancel}
	if mirror.exits == nil {
		mirror.exits = make(map[int]*androidAppExit)
	}
	mirror.exits[target.ID] = exit
	mirror.exitError = nil
	mirror.scans.Go(func() {
		defer cancel()
		exit.result <- mirror.tools.ExitApp(ctx, mirror.host.Address, target)
		wake()
	})
}

func (mirror *androidMirror) previousDisplay() int {
	for _, id := range slices.Backward(mirror.history) {
		if d, ok := displayByID(mirror.displays, id); ok && (id == 0 || d.App != "") {
			return id
		}
	}
	return 0
}

func (mirror *androidMirror) setDisplay(id int) {
	if i := slices.Index(mirror.history, id); i >= 0 {
		mirror.history = mirror.history[:i]
	} else {
		mirror.history = append(mirror.history, mirror.display)
	}
	mirror.display = id
	mirror.retries = 0
	mirror.retryAfter = time.Time{}
	mirror.tabsRevision++
}

func (m *Mod) switchAndroidDisplay(id int) {
	if id == m.mirror.display {
		return
	}
	m.releaseDesktopInput()
	m.mirror.setDisplay(id)
	m.restartMirror()
	m.renderDisplays()
	m.listDirty, m.dirty = true, true
	m.revealTab = true
}

func (mirror *androidMirror) updateDisplays(displays []scrcpy.Display) int {
	before := mirror.displays
	// A transient task-list failure still returns display IDs. Keep their last
	// known tabs until Android reports which apps are running again.
	for i, d := range displays {
		if !d.TasksKnown && d.App == "" {
			if old, ok := displayByID(before, d.ID); ok {
				displays[i].App, displays[i].TaskID = old.App, old.TaskID
				displays[i].Home, displays[i].Inactive = old.Home, old.Inactive
			}
		}
	}
	mirror.displays = displays
	first := !mirror.indexed
	mirror.indexed = true
	current, exists := displayByID(displays, mirror.display)
	old, _ := displayByID(before, mirror.display)
	focused := slices.IndexFunc(displays, func(d scrcpy.Display) bool {
		return d.Focused && (d.ID == 0 || (d.App != "" && !d.Inactive))
	})
	focusChanged := focused >= 0 && mirror.lastFocus != displays[focused].ID
	if focused >= 0 {
		mirror.lastFocus = displays[focused].ID
	} else if first {
		mirror.lastFocus = -1
	}
	if first {
		return 0
	}
	if mirror.pinned && exists && (current.ID == 0 || current.App != "") {
		return mirror.display
	}
	mirror.pinned = false
	if focused >= 0 {
		d := displays[focused]
		previous, _ := displayByID(before, d.ID)
		if focusChanged || !exists || (previous.TasksKnown && previous.App == "" && d.App != "") {
			return d.ID
		}
	}
	// An injected launcher tap can leave global input focus on the launcher
	// even after the emulator opens the app on a separate display.
	for _, d := range slices.Backward(displays) {
		if d.ID == 0 || d.ID == mirror.display || d.Inactive {
			continue
		}
		old, exists := displayByID(before, d.ID)
		newDisplay := !exists && d.App != ""
		openedApp := exists && old.TasksKnown && (old.App == "" || old.Inactive) && d.App != ""
		if newDisplay || openedApp {
			return d.ID
		}
	}
	if !exists || (mirror.display != 0 && current.TasksKnown && current.App == "" && old.App != "") {
		return mirror.previousDisplay()
	}
	return mirror.display
}

func (mirror *androidMirror) finishAppExit(target scrcpy.Display, err error) {
	mirror.exitError = err
	mirror.tabsRevision++
	if err == nil {
		// Discard snapshots taken before removal so a closed tab cannot reappear.
		if mirror.cancelScan != nil {
			mirror.cancelScan()
			mirror.scan, mirror.cancelScan = nil, nil
		}
		// Launcher-tap detection may still be reading the previous slice.
		mirror.displays = slices.Clone(mirror.displays)
		for i, d := range mirror.displays {
			if d.ID == target.ID && d.TaskID == target.TaskID && d.App == target.App {
				mirror.displays[i].App, mirror.displays[i].TaskID = "", 0
				break
			}
		}
		mirror.pinned = true
	}
}

// Advance task discovery independently of video frames. The owner switches the
// stream after consuming the result on its own session thread.
func (mirror *androidMirror) pollDisplays(wake func()) int {
	next := mirror.display
	for id, exit := range mirror.exits {
		select {
		case err := <-exit.result:
			delete(mirror.exits, id)
			mirror.finishAppExit(exit.target, err)
			if err == nil && next == id {
				next = 0
			}
			mirror.refreshDisplays(wake)
		default:
		}
	}
	if len(mirror.exits) > 0 || next != mirror.display {
		return next
	}
	select {
	case result := <-mirror.scan:
		mirror.scan, mirror.cancelScan = nil, nil
		if result.display != mirror.display {
			mirror.refreshDisplays(wake)
			return next
		}
		if result.err == nil {
			before := mirror.displays
			next = mirror.updateDisplays(result.displays)
			if !slices.Equal(before, mirror.displays) {
				mirror.tabsRevision++
			}
		}
		mirror.nextScan = time.Now().Add(time.Second)
	default:
		if !mirror.nextScan.IsZero() && !time.Now().Before(mirror.nextScan) {
			mirror.refreshDisplays(wake)
		}
	}
	return next
}
