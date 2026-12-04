//go:build windows && !onix_drm

package main

/*
#include <windows.h>
static void activateWindow(HWND hwnd) {
	if (IsIconic(hwnd)) ShowWindow(hwnd, SW_RESTORE);
	SetForegroundWindow(hwnd);
}
*/
import "C"

import (
	"unsafe"

	"github.com/onix-engine/onix/window"
	"onrdp/internal/platform"
)

// Onix updates the DirectComposition clip when the native window changes state.
func observeWindow(ctx, _ *window.Context, w *platform.DesktopWindow) (poll, release func()) {
	handle := ctx.NativeHandle()
	w.Activate = func() { C.activateWindow((C.HWND)(unsafe.Pointer(handle))) }
	return func() {}, func() {}
}
