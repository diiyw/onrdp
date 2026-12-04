//go:build darwin && !ios && !onix_drm

package main

/*
#include <stdint.h>
uintptr_t onrdpWatchMacWindow(uintptr_t handle, int session);
int onrdpTakeZoomAction(uintptr_t controls);
int onrdpTakeFullscreenExit(uintptr_t controls);
void onrdpZoomMacWindow(uintptr_t handle);
void onrdpActivateMacWindow(uintptr_t handle);
void onrdpReleaseMacControls(uintptr_t controls);
*/
import "C"

import (
	"github.com/onix-engine/onix/window"
	"onrdp/internal/platform"
)

func observeWindow(ctx, launcher *window.Context, w *platform.DesktopWindow) (poll, release func()) {
	handle := C.uintptr_t(ctx.NativeHandle())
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
		}, release
	}
	return func() {
		if C.onrdpTakeZoomAction(controls) != 0 {
			ctx.ActivateRender()
			if w.FullscreenAction == nil || !w.FullscreenAction() {
				C.onrdpZoomMacWindow(handle)
			}
		}
	}, release
}
