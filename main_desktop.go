//go:build !android && !ios && !onix_drm

package main

import (
	"io/fs"
	"runtime"

	"github.com/onix-engine/onix"
	"github.com/onix-engine/onix/input"
	"github.com/onix-engine/onix/project"
	"github.com/onix-engine/onix/render"
	"github.com/onix-engine/onix/ui"
	"github.com/onix-engine/onix/window"
	"onrdp/internal/platform"
)

const windowCornerRadius = 16

func runProject(plan project.ProjectPlan, source fs.FS) error {
	plan.Spec.Viewport.Mode = window.ViewportModeAdaptive
	plan.Spec.Viewport.Width, plan.Spec.Viewport.Height = 1, 1
	plan.Spec.Window.Decorations = window.DecorationNone
	// A positive title bar height embeds AppKit's standard buttons in the tab strip.
	plan.Spec.Window.TitleBarHeight = 40
	plan.Spec.Window.CornerRadius = windowCornerRadius
	if runtime.GOOS == "linux" && render.CompiledBackend == render.BackendVulkan {
		// Wayland composites the transparent pixels outside the corner mask.
		plan.Spec.Window.Transparent = true
	}
	var application onix.Application
	keyboards := desktopKeyboards{windows: make(map[*keyboardCapture]struct{})}
	var pending []*platform.DesktopWindow
	launcher := &platform.DesktopWindow{OpenFullscreen: func(w *platform.DesktopWindow) {
		pending = append(pending, w)
	}}
	polls := make(map[*platform.DesktopWindow]func())
	var launcherContext *window.Context
	add := func(w *platform.DesktopWindow) error {
		windowPlan := plan
		if w.IsSession() {
			windowPlan.Spec.Window.Decorations = window.DecorationSystem
			windowPlan.Spec.Window.TitleBarHeight = 0
			windowPlan.Spec.Window.CornerRadius = 0
			windowPlan.Spec.Window.Transparent = false
		} else if runtime.GOOS == "windows" {
			// Let the renderer composite the rounded frame with per-pixel alpha.
			windowPlan.Spec.Window.Transparent = true
			windowPlan.Spec.Window.Border = new(false)
			windowPlan.Spec.ClearColor = "#00000000"
		}
		app, err := newProjectWindow(windowPlan, source, w)
		if err != nil {
			return err
		}
		if w == launcher {
			launcherContext = app.Context
		}
		poll, release, err := observeWindow(app, launcherContext, w)
		if err != nil {
			app.Destroy()
			return err
		}
		keyboard := installWindowKeyboard(app, w, &keyboards)
		polls[w] = poll
		w.RequestClose = func() { app.RequestClose() }
		if err := application.Add(app, func() {
			keyboards.remove(keyboard)
			release()
			delete(polls, w)
			w.DidClose(nil)
		}); err != nil {
			keyboards.remove(keyboard)
			release()
			delete(polls, w)
			app.Destroy()
			return err
		}
		if w.IsSession() {
			app.SetMouseCaptured(false)
			app.ToggleFullscreen()
		}
		return nil
	}
	if err := add(launcher); err != nil {
		return err
	}
	application.BetweenFrames = func() error {
		for _, poll := range polls {
			poll()
		}
		// Creating a native surface switches render devices. Finish the
		// current window's input and draw before mounting another.
		for _, w := range pending {
			if w.Closing() {
				w.DidClose(nil)
			} else if err := add(w); err != nil {
				w.DidClose(err)
			}
		}
		clear(pending)
		pending = pending[:0]
		keyboards.poll()
		return nil
	}
	return application.Run()
}

func installWindowKeyboard(app *onix.App, w *platform.DesktopWindow, keyboards *desktopKeyboards) *keyboardCapture {
	var keyboard *keyboardCapture
	if w.Keyboard.Ready != nil {
		focused, pointer, grab := nativeKeyboard(app.Context)
		wakeAt := app.WakeAt
		if pointer == nil {
			wakeAt = nil
			pointer = func() (float32, float32, bool) {
				state, _ := app.World.GetResource[*input.State]()
				p := state.Pointer()
				return p.X, p.Y, p.Device == input.PointerDeviceMouse
			}
		}
		keyboard = &keyboardCapture{session: &w.Keyboard, focused: focused, pointer: pointer, grab: grab, wakeAt: wakeAt}
		w.Keyboard.Active = keyboard.ready
		w.Keyboard.Blur = func() { ui.FocusControl(app.World, 0) }
		keyboards.windows[keyboard] = struct{}{}
		app.AddInputHandler(input.PhaseGlobal, keyboards.handler(keyboard))
	}
	return keyboard
}
