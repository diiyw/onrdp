//go:build darwin && !ios && !onix_drm

package main

/*
#cgo CFLAGS: -x objective-c -fblocks
#cgo LDFLAGS: -framework AppKit
#import <AppKit/AppKit.h>
#import <Carbon/Carbon.h>
#import <objc/runtime.h>

static char captureKey;

static BOOL keyboardFocused(NSWindow *window) {
	return NSApp.active && window.isKeyWindow && !window.attachedSheet;
}

static uintptr_t monitorWindowKeys(uintptr_t handle, uintptr_t launcherHandle) {
	// Let held letters generate normal AppKit text input in the terminal.
	[[NSUserDefaults standardUserDefaults] registerDefaults:@{@"ApplePressAndHoldEnabled": @NO}];
	NSWindow *window = (NSWindow *)handle;
	NSWindow *launcher = (NSWindow *)launcherHandle;
	// An app-local monitor delivers window events before menu equivalents.
	NSEventMask mask = NSEventMaskKeyDown | NSEventMaskKeyUp | NSEventMaskFlagsChanged;
	id monitor = [NSEvent addLocalMonitorForEventsMatchingMask:mask handler:^NSEvent *(NSEvent *key) {
		if ((key.window ?: NSApp.keyWindow) != window || !keyboardFocused(window))
			return key;
		// Handle physical Escape before either AppKit or the remote keyboard takes it.
		NSEventModifierFlags shortcuts = NSEventModifierFlagCommand | NSEventModifierFlagControl |
		                                NSEventModifierFlagOption | NSEventModifierFlagShift;
		if (!(key.modifierFlags & shortcuts) && (key.type == NSEventTypeKeyDown || key.type == NSEventTypeKeyUp) &&
		    key.keyCode == kVK_Escape && (window.styleMask & NSWindowStyleMaskFullScreen)) {
			if (key.type == NSEventTypeKeyDown && !key.isARepeat) [launcher performClose:nil];
			return nil;
		}
		if (!objc_getAssociatedObject(window, &captureKey)) return key;
		NSView *view = window.contentView;
		switch (key.type) {
		case NSEventTypeKeyDown: [view keyDown:key]; break;
		case NSEventTypeKeyUp: [view keyUp:key]; break;
		case NSEventTypeFlagsChanged: [view flagsChanged:key]; break;
		default: return key;
		}
		return nil;
	}];
	return (uintptr_t)monitor;
}

static void setKeyboardCapture(uintptr_t handle, int active) {
	objc_setAssociatedObject((NSWindow *)handle, &captureKey, active ? @YES : nil, OBJC_ASSOCIATION_RETAIN_NONATOMIC);
}

static void removeWindowKeyMonitor(uintptr_t monitor) {
	[NSEvent removeMonitor:(id)monitor];
}

static int focusedHandle(uintptr_t handle) { return keyboardFocused((NSWindow *)handle); }

static int clientPointer(uintptr_t handle, double *x, double *y) {
	NSWindow *window = (NSWindow *)handle;
	NSPoint screen = NSEvent.mouseLocation;
	if ([NSWindow windowNumberAtPoint:screen belowWindowWithWindowNumber:0] != window.windowNumber)
		return 0;
	NSView *view = window.contentView;
	NSPoint point = [view convertPoint:[window convertPointFromScreen:screen] fromView:nil];
	if (!NSPointInRect(point, view.bounds)) return 0;
	// Keep native window controls outside the keyboard capture region.
	if ([view hitTest:[view convertPoint:point toView:view.superview]] != view) return 0;
	*x = point.x;
	*y = point.y;
	return 1;
}
*/
import "C"

import "github.com/onix-engine/onix/window"

func monitorMacWindowKeys(ctx, launcher *window.Context) func() {
	monitor := C.monitorWindowKeys(C.uintptr_t(ctx.NativeHandle()), C.uintptr_t(launcher.NativeHandle()))
	return func() { C.removeWindowKeyMonitor(monitor) }
}

func nativeKeyboard(ctx *window.Context) (func() bool, func() (float32, float32, bool), func() func()) {
	id := C.uintptr_t(ctx.NativeHandle())
	return func() bool { return C.focusedHandle(id) != 0 },
		func() (float32, float32, bool) {
			var x, y C.double
			if C.clientPointer(id, &x, &y) == 0 {
				return 0, 0, false
			}
			logicalX, logicalY := ctx.GetLogicalXY(float64(x), float64(y))
			return float32(logicalX), float32(logicalY), true
		}, func() func() {
			C.setKeyboardCapture(id, 1)
			return func() { C.setKeyboardCapture(id, 0) }
		}
}
