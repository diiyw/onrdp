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

	"github.com/onix-engine/onix"
	"github.com/onix-engine/onix/window"
	"onrdp/internal/platform"
)

func observeWindow(app *onix.App, _ *window.Context, w *platform.DesktopWindow) (poll, release func(), err error) {
	hwnd := (C.HWND)(unsafe.Pointer(app.Context.NativeHandle()))
	w.Activate = func() { C.activateWindow(hwnd) }
	if w.SetFrameVisible == nil {
		return func() {}, func() {}, nil
	}

	maximized := C.IsZoomed(hwnd) != 0
	w.SetFrameVisible(!maximized)
	return func() {
		if next := C.IsZoomed(hwnd) != 0; next != maximized {
			maximized = next
			w.SetFrameVisible(!maximized)
		}
	}, func() {}, nil
}
