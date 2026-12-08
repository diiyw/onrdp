//go:build linux && !android && !onix_drm

package main

/*
#cgo pkg-config: x11 xext
#include <X11/Xlib.h>
#include <X11/Xatom.h>
#include <X11/extensions/shape.h>

typedef struct {
	Display *display;
	Window window;
	Atom state, fullscreen, maximizedX, maximizedY;
	int width, height;
} ShapeTracker;

// Use a separate event queue so tracking the outline never consumes Onix input.
static int watchShape(ShapeTracker *t, Window window) {
	t->display = XOpenDisplay(NULL);
	if (!t->display) return 0;
	int eventBase, errorBase;
	if (!XShapeQueryExtension(t->display, &eventBase, &errorBase)) {
		XCloseDisplay(t->display);
		return 0;
	}
	t->window = window;
	t->state = XInternAtom(t->display, "_NET_WM_STATE", False);
	t->fullscreen = XInternAtom(t->display, "_NET_WM_STATE_FULLSCREEN", False);
	t->maximizedX = XInternAtom(t->display, "_NET_WM_STATE_MAXIMIZED_HORZ", False);
	t->maximizedY = XInternAtom(t->display, "_NET_WM_STATE_MAXIMIZED_VERT", False);
	XSelectInput(t->display, window, StructureNotifyMask | PropertyChangeMask);
	return 1;
}

static void activateX11(ShapeTracker *t) {
	XMapRaised(t->display, t->window);
	XEvent event = {0};
	event.xclient.type = ClientMessage;
	event.xclient.window = t->window;
	event.xclient.message_type = XInternAtom(t->display, "_NET_ACTIVE_WINDOW", False);
	event.xclient.format = 32;
	event.xclient.data.l[0] = 1;
	XSendEvent(t->display, DefaultRootWindow(t->display), False, SubstructureRedirectMask | SubstructureNotifyMask, &event);
	XFlush(t->display);
}

static int shapeChanged(ShapeTracker *t) {
	int changed = 0;
	while (XPending(t->display)) {
		XEvent event;
		XNextEvent(t->display, &event);
		if (event.type == PropertyNotify && event.xproperty.atom == t->state) changed = 1;
		if (event.type == ConfigureNotify &&
		    (event.xconfigure.width != t->width || event.xconfigure.height != t->height)) changed = 1;
	}
	return changed;
}

static int windowState(ShapeTracker *t) {
	Atom type;
	int format;
	unsigned long count, remaining;
	unsigned char *data = NULL;
	int fullscreen = 0, maximizedX = 0, maximizedY = 0;
	if (XGetWindowProperty(t->display, t->window, t->state, 0, 64, False, XA_ATOM,
	                       &type, &format, &count, &remaining, &data) == Success && type == XA_ATOM && format == 32) {
		Atom *states = (Atom *)data;
		for (unsigned long i = 0; i < count; i++) {
			fullscreen |= states[i] == t->fullscreen;
			maximizedX |= states[i] == t->maximizedX;
			maximizedY |= states[i] == t->maximizedY;
		}
	}
	XFree(data);
	return fullscreen ? 2 : (maximizedX && maximizedY);
}
*/
import "C"

import (
	"math"

	"github.com/onix-engine/onix"
	"github.com/onix-engine/onix/window"
	"onrdp/internal/platform"
)

func observeWindow(app *onix.App, _ *window.Context, w *platform.DesktopWindow) (poll, release func(), err error) {
	ctx := app.Context
	id := ctx.NativeX11Window()
	if id == 0 {
		ctx.SetRoundedCorners(!w.IsSession())
		return func() {}, func() {}, nil
	}
	var tracker C.ShapeTracker
	if C.watchShape(&tracker, C.Window(id)) == 0 {
		return func() {}, func() {}, nil
	}
	w.Activate = func() { C.activateX11(&tracker) }
	if w.IsSession() {
		entered := C.windowState(&tracker) == 2
		return func() {
			if C.shapeChanged(&tracker) != 0 {
				full := C.windowState(&tracker) == 2
				if entered && !full {
					w.RequestClose()
				}
				entered = full
			}
		}, func() { C.XCloseDisplay(tracker.display) }, nil
	}
	ctx.SetBorderVisible(false)
	applyWindowShape(&tracker)
	return func() {
		if C.shapeChanged(&tracker) != 0 {
			applyWindowShape(&tracker)
		}
	}, func() { C.XCloseDisplay(tracker.display) }, nil
}

func applyWindowShape(t *C.ShapeTracker) {
	var attrs C.XWindowAttributes
	if C.XGetWindowAttributes(t.display, t.window, &attrs) == 0 {
		return
	}
	t.width, t.height = attrs.width, attrs.height
	width, height := int(t.width), int(t.height)
	r := min(windowCornerRadius, width/2, height/2)
	if r == 0 || C.windowState(t) != 0 {
		C.XShapeCombineMask(t.display, t.window, C.ShapeBounding, 0, 0, C.None, C.ShapeSet)
	} else {
		// One scanline per rounded edge row and a single full-width middle band.
		var rows [2*windowCornerRadius + 1]C.XRectangle
		for y := 0; y < r; y++ {
			dy := float64(r-y) - 0.5
			inset := int(math.Round(float64(r) - math.Sqrt(float64(r*r)-dy*dy)))
			row := C.XRectangle{x: C.short(inset), y: C.short(y), width: C.ushort(width - 2*inset), height: 1}
			rows[y] = row
			row.y = C.short(height - 1 - y)
			rows[2*r-y] = row
		}
		rows[r] = C.XRectangle{y: C.short(r), width: C.ushort(width), height: C.ushort(height - 2*r)}
		C.XShapeCombineRectangles(t.display, t.window, C.ShapeBounding, 0, 0, &rows[0], C.int(2*r+1), C.ShapeSet, C.YXBanded)
	}
	C.XFlush(t.display)
}
