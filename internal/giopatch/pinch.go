package giopatch

import _ "embed"

// The pointer-gestures protocol's client code, made by wayland-scanner
// 1.22 from wayland-protocols' unstable/pointer-gestures/
// pointer-gestures-unstable-v1.xml.
var (
	//go:embed files/wayland_pointer_gestures.h
	pointerGesturesHeader string
	//go:embed files/wayland_pointer_gestures.c
	pointerGesturesCode string
)

// waylandBuild is the build constraint of Gio's Wayland files.
const waylandBuild = "//go:build ((linux && !android) || freebsd) && !nowayland\n\n"

// pinch delivers a trackpad's pinch, which Gio drops: on macOS
// (magnifyWithEvent), Wayland (zwp_pointer_gestures_v1) and X11 (XInput
// 2.4 gestures, from libXi loaded at run time, so building needs no
// more than Gio does). As browsers do, a pinch arrives as a scroll with
// the shortcut modifier (Ctrl, Cmd on macOS) held, of
// -400·ln(scale) pixels: zoom handlers that take Ctrl or Cmd and the
// wheel follow a pinch, and exp(-dy/400) is its exact scale. Windows
// already sends a precision touchpad's pinch to apps as Ctrl and the
// wheel.
var pinch = []patch{
	{
		file: "app/giode_pinch.go",
		new: `// Added by giode's Gio patches: trackpad pinches.

package app

import (
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
)

// giodePinchScroll is how far, in pixels, a pinch scaling by e scrolls.
const giodePinchScroll = 400

// giodePinchEvent is a pinch scaling by factor at pos: a scroll with the
// shortcut modifier held, as browsers deliver it.
func giodePinchEvent(pos f32.Point, factor float64, mods key.Modifiers, t time.Duration, btns pointer.Buttons) pointer.Event {
	return pointer.Event{
		Kind:      pointer.Scroll,
		Source:    pointer.Mouse,
		Position:  pos,
		Buttons:   btns,
		Time:      t,
		Scroll:    f32.Point{Y: float32(-giodePinchScroll * math.Log(factor))},
		Modifiers: mods | key.ModShortcut,
	}
}
`,
	},

	// macOS.
	{
		file: "app/os_macos.m",
		old:  `- (void)scrollWheel:(NSEvent *)event {`,
		new: `- (void)magnifyWithEvent:(NSEvent *)event {
	// giode: a trackpad pinch.
	NSPoint p = [self convertPoint:[event locationInWindow] fromView:nil];
	CGFloat height = self.bounds.size.height;
	gio_giodeMagnify(self.handle, p.x, height - p.y, [event magnification], [event timestamp], [event modifierFlags]);
}
- (void)scrollWheel:(NSEvent *)event {`,
	},
	{
		file: "app/os_macos.go",
		old: `//export gio_onDraw
func gio_onDraw(h C.uintptr_t) {`,
		new: `//export gio_giodeMagnify
func gio_giodeMagnify(h C.uintptr_t, x, y, mag C.CGFloat, ti C.double, mods C.NSUInteger) {
	w := windowFor(h)
	f := 1 + float64(mag)
	if f <= 0 {
		return
	}
	t := time.Duration(float64(ti)*float64(time.Second) + .5)
	w.ProcessEvent(giodePinchEvent(f32.Point{X: float32(x) * w.scale, Y: float32(y) * w.scale}, f, convertMods(mods), t, w.pointerBtns))
}

//export gio_onDraw
func gio_onDraw(h C.uintptr_t) {`,
	},

	// Wayland.
	{file: "app/wayland_pointer_gestures.h", new: waylandBuild + pointerGesturesHeader},
	{file: "app/wayland_pointer_gestures.c", new: waylandBuild + pointerGesturesCode},
	{
		file: "app/giode_pinch_wayland.c",
		new: waylandBuild + `// Added by giode's Gio patches: trackpad pinches on Wayland.

#include <wayland-client.h>
#include "wayland_pointer_gestures.h"
#include "_cgo_export.h"

const struct zwp_pointer_gesture_pinch_v1_listener giode_pinch_listener = {
	.begin = giode_onPinchBegin,
	.update = giode_onPinchUpdate,
	.end = giode_onPinchEnd,
};
`,
	},
	{
		file: "app/giode_pinch_wayland.go",
		new: waylandBuild + `// Added by giode's Gio patches: trackpad pinches on Wayland.

package app

/*
#cgo linux pkg-config: wayland-client
#cgo freebsd openbsd LDFLAGS: -lwayland-client
#cgo freebsd CFLAGS: -I/usr/local/include
#cgo freebsd LDFLAGS: -L/usr/local/lib

#include <wayland-client.h>
#include "wayland_pointer_gestures.h"

extern const struct zwp_pointer_gesture_pinch_v1_listener giode_pinch_listener;
*/
import "C"

import (
	"time"
	"unsafe"
)

var giodeGestures *C.struct_zwp_pointer_gestures_v1

// giodePinch is a seat's pinch gesture and the scale it reached.
type giodePinch struct {
	gesture *C.struct_zwp_pointer_gesture_pinch_v1
	scale   float64
}

var giodePinches = map[*wlSeat]*giodePinch{}

// giodeGesturesBind binds the compositor's pointer gestures, and the
// seat's pinch when its pointer came first.
func giodeGesturesBind(d *wlDisplay, reg *C.struct_wl_registry, name C.uint32_t) {
	giodeGestures = (*C.struct_zwp_pointer_gestures_v1)(C.wl_registry_bind(reg, name, &C.zwp_pointer_gestures_v1_interface, 1))
	if d.seat != nil {
		giodePinchBind(d.seat)
	}
}

// giodePinchBind listens to the pinches of the seat's pointer.
func giodePinchBind(s *wlSeat) {
	if giodeGestures == nil || s.pointer == nil || giodePinches[s] != nil {
		return
	}
	g := C.zwp_pointer_gestures_v1_get_pinch_gesture(giodeGestures, s.pointer)
	C.zwp_pointer_gesture_pinch_v1_add_listener(g, &C.giode_pinch_listener, unsafe.Pointer(s.seat))
	giodePinches[s] = &giodePinch{gesture: g, scale: 1}
}

// giodePinchRelease stops listening, as the seat's pointer goes.
func giodePinchRelease(s *wlSeat) {
	if p := giodePinches[s]; p != nil {
		C.zwp_pointer_gesture_pinch_v1_destroy(p.gesture)
		delete(giodePinches, s)
	}
}

//export giode_onPinchBegin
func giode_onPinchBegin(data unsafe.Pointer, g *C.struct_zwp_pointer_gesture_pinch_v1, serial, t C.uint32_t, surf *C.struct_wl_surface, fingers C.uint32_t) {
	s := callbackLoad(data).(*wlSeat)
	if p := giodePinches[s]; p != nil {
		p.scale = 1
	}
}

//export giode_onPinchUpdate
func giode_onPinchUpdate(data unsafe.Pointer, g *C.struct_zwp_pointer_gesture_pinch_v1, t C.uint32_t, dx, dy, scale, rotation C.wl_fixed_t) {
	s := callbackLoad(data).(*wlSeat)
	p, w := giodePinches[s], s.pointerFocus
	sc := float64(fromFixed(scale))
	if p == nil || w == nil || sc <= 0 {
		return
	}
	// The scale is from the start of the pinch.
	f := sc / p.scale
	p.scale = sc
	w.ProcessEvent(giodePinchEvent(w.lastPos, f, w.disp.xkb.Modifiers(), time.Duration(t)*time.Millisecond, w.pointerBtns))
}

//export giode_onPinchEnd
func giode_onPinchEnd(data unsafe.Pointer, g *C.struct_zwp_pointer_gesture_pinch_v1, serial, t C.uint32_t, cancelled C.int32_t) {
	s := callbackLoad(data).(*wlSeat)
	if p := giodePinches[s]; p != nil {
		p.scale = 1
	}
}
`,
	},
	{
		file: "app/os_wayland.go",
		old:  `	case "wl_shm":`,
		new: `	case "zwp_pointer_gestures_v1":
		giodeGesturesBind(d, reg, name)
	case "wl_shm":`,
	},
	{
		file: "app/os_wayland.go",
		old: `		s.pointer = C.wl_seat_get_pointer(s.seat)
		C.wl_pointer_add_listener(s.pointer, &C.gio_pointer_listener, unsafe.Pointer(s.seat))
	case s.pointer != nil && caps&C.WL_SEAT_CAPABILITY_POINTER == 0:
		C.wl_pointer_release(s.pointer)`,
		new: `		s.pointer = C.wl_seat_get_pointer(s.seat)
		C.wl_pointer_add_listener(s.pointer, &C.gio_pointer_listener, unsafe.Pointer(s.seat))
		giodePinchBind(s)
	case s.pointer != nil && caps&C.WL_SEAT_CAPABILITY_POINTER == 0:
		giodePinchRelease(s)
		C.wl_pointer_release(s.pointer)`,
	},

	// X11.
	{
		file: "app/giode_pinch_x11.go",
		new: `// SPDX-License-Identifier: Unlicense OR MIT

//go:build ((linux && !android) || freebsd || openbsd) && !nox11

// Added by giode's Gio patches: trackpad pinches on X11, from XInput 2.4
// gesture events. libXi is loaded at run time, so building needs only
// what Gio needs; without it, or with an older X server, there are no
// pinches.

package app

/*
#cgo linux LDFLAGS: -ldl
#cgo freebsd openbsd CFLAGS: -I/usr/X11R6/include -I/usr/local/include
#cgo freebsd openbsd LDFLAGS: -L/usr/X11R6/lib -L/usr/local/lib

#include <stdlib.h>
#include <dlfcn.h>
#include <X11/Xlib.h>

// From XI2.h and XInput2.h (XI 2.4), so libXi's headers aren't needed.
typedef struct { int deviceid; int mask_len; unsigned char *mask; } giodeXIEventMask;
typedef struct { int base, latched, locked, effective; } giodeXIState;
typedef struct {
	int type;
	unsigned long serial;
	Bool send_event;
	Display *display;
	int extension;
	int evtype;
	Time time;
	int deviceid;
	int sourceid;
	int detail;
	Window root;
	Window event;
	Window child;
	double root_x, root_y;
	double event_x, event_y;
	double delta_x, delta_y;
	double delta_unaccel_x, delta_unaccel_y;
	double scale;
	double delta_angle;
	int flags;
	giodeXIState mods;
	giodeXIState group;
} giodeXIGesturePinchEvent;

#define GIODE_XI_PINCH_BEGIN 27
#define GIODE_XI_PINCH_END 29

// giode_xi_init asks for the window's pinch events, returning the XInput
// extension's opcode, or -1 when they can't be had.
static int giode_xi_init(Display *dpy, Window win) {
	int opcode, ev, err;
	if (!XQueryExtension(dpy, "XInputExtension", &opcode, &ev, &err)) {
		return -1;
	}
	void *lib = dlopen("libXi.so.6", RTLD_LAZY | RTLD_LOCAL);
	if (lib == NULL) {
		return -1;
	}
	int (*query)(Display *, int *, int *) = dlsym(lib, "XIQueryVersion");
	int (*selectEvents)(Display *, Window, giodeXIEventMask *, int) = dlsym(lib, "XISelectEvents");
	if (query == NULL || selectEvents == NULL) {
		return -1;
	}
	int major = 2, minor = 4;
	if (query(dpy, &major, &minor) != Success || major < 2 || (major == 2 && minor < 4)) {
		return -1;
	}
	unsigned char mask[4] = {0};
	for (int e = GIODE_XI_PINCH_BEGIN; e <= GIODE_XI_PINCH_END; e++) {
		mask[e >> 3] |= 1 << (e & 7);
	}
	giodeXIEventMask m = {1, sizeof(mask), mask}; // XIAllMasterDevices
	selectEvents(dpy, win, &m, 1);
	return opcode;
}

// giode_xi_pinch reads a pinch event: its phase (0 begin, 1 update,
// 2 end), position and scale since the start. It returns 0 for other
// events.
static int giode_xi_pinch(Display *dpy, XEvent *xev, int opcode, int *phase, double *x, double *y, double *scale) {
	XGenericEventCookie *c = &xev->xcookie;
	if (c->extension != opcode || !XGetEventData(dpy, c)) {
		return 0;
	}
	int ok = 0;
	if (c->evtype >= GIODE_XI_PINCH_BEGIN && c->evtype <= GIODE_XI_PINCH_END) {
		giodeXIGesturePinchEvent *e = c->data;
		*phase = c->evtype - GIODE_XI_PINCH_BEGIN;
		*x = e->event_x;
		*y = e->event_y;
		*scale = e->scale;
		ok = 1;
	}
	XFreeEventData(dpy, c);
	return ok;
}
*/
import "C"

import (
	"time"

	"gioui.org/f32"
)

// giodeXIPinch is a window's XInput opcode and the scale its pinch
// reached.
type giodeXIPinch struct {
	opcode C.int
	scale  float64
}

var giodeXIPinches = map[*x11Window]*giodeXIPinch{}

func giodeXIInit(w *x11Window) {
	if op := C.giode_xi_init(w.x, w.xw); op >= 0 {
		giodeXIPinches[w] = &giodeXIPinch{opcode: op, scale: 1}
	}
}

// giodeXIEvent handles a generic event, a pinch among them.
func (w *x11Window) giodeXIEvent(xev *C.XEvent) {
	p := giodeXIPinches[w]
	if p == nil {
		return
	}
	var phase C.int
	var x, y, scale C.double
	if C.giode_xi_pinch(w.x, xev, p.opcode, &phase, &x, &y, &scale) == 0 {
		return
	}
	if phase != 1 {
		p.scale = 1
		return
	}
	sc := float64(scale)
	if sc <= 0 {
		return
	}
	f := sc / p.scale
	p.scale = sc
	w.ProcessEvent(giodePinchEvent(f32.Point{X: float32(x), Y: float32(y)}, f, w.xkb.Modifiers(), time.Duration(time.Now().UnixMilli())*time.Millisecond, w.pointerBtns))
}
`,
	},
	{
		file: "app/os_x11.go",
		old: `	// make the window visible on the screen
	C.XMapWindow(dpy, win)`,
		new: `	// giode: trackpad pinches.
	giodeXIInit(w)

	// make the window visible on the screen
	C.XMapWindow(dpy, win)`,
	},
	{
		file: "app/os_x11.go",
		old: `		case C.KeyPress, C.KeyRelease:
			ks := key.Press`,
		new: `		case C.GenericEvent:
			// giode: XInput 2.4 pinches.
			w.giodeXIEvent(xev)
		case C.KeyPress, C.KeyRelease:
			ks := key.Press`,
	},
}
