//go:build darwin && !ios && !onix_drm

package main

/*
#include <stdint.h>
uintptr_t onrdpWatchMacWindow(uintptr_t handle, int session);
int onrdpMacWindowVisible(uintptr_t handle);
int onrdpTakeZoomAction(uintptr_t controls);
int onrdpTakeFullscreenExit(uintptr_t controls);
void onrdpZoomMacWindow(uintptr_t handle);
void onrdpActivateMacWindow(uintptr_t handle);
void onrdpReleaseMacControls(uintptr_t controls);
*/
import "C"

import (
	"github.com/onix-engine/onix"
	"github.com/onix-engine/onix/ecs"
	"github.com/onix-engine/onix/window"
	"onrdp/internal/platform"
)

func observeWindow(app *onix.App, launcher *window.Context, w *platform.DesktopWindow) (poll, release func(), err error) {
	ctx := app.Context
	handle := C.uintptr_t(ctx.NativeHandle())
	// Keep running updates for hidden windows. Skip the render stage so Metal
	// cannot block the AppKit thread waiting for an occluded window's drawable.
	schedule := app.Schedule(onix.StageRender)
	draw := *schedule
	*schedule = *ecs.NewSchedule(string(onix.StageRender))
	if err := app.AddSystem(onix.StageRender, ecs.SystemConfig{
		Name: "render_visible_window",
		RunIf: []ecs.Condition{func(*ecs.SystemContext) bool {
			return C.onrdpMacWindowVisible(handle) != 0
		}},
		System: func(c *ecs.SystemContext) error { return draw.Run(c.World) },
	}); err != nil {
		return nil, nil, err
	}
	var session C.int
	if w.IsSession() {
		session = 1
	}
	controls := C.onrdpWatchMacWindow(handle, session)
	removeMonitor := monitorMacWindowKeys(ctx, launcher)
	w.Activate = func() { C.onrdpActivateMacWindow(handle) }
	release = func() {
		removeMonitor()
		C.onrdpReleaseMacControls(controls)
	}
	if w.IsSession() {
		return func() {
			if C.onrdpTakeFullscreenExit(controls) != 0 {
				w.RequestClose()
			}
		}, release, nil
	}
	return func() {
		if C.onrdpTakeZoomAction(controls) != 0 {
			ctx.ActivateRender()
			if w.FullscreenAction == nil || !w.FullscreenAction() {
				C.onrdpZoomMacWindow(handle)
			}
		}
	}, release, nil
}
