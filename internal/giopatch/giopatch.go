// Package giopatch builds apps against a patched copy of Gio, for fixes
// and hooks Gio hasn't released: on Android, rendering at the display's
// refresh rate and keeping held keys repeating; everywhere, the hook
// behind giode.App's Config.Underlay. The copy lives in the user cache directory;
// the app's go.mod is left alone: the build gets a temporary copy of it
// with a replace directive, passed with -modfile to the go build and go
// list commands run in the app's module. (Not through GOFLAGS: go
// refuses -modfile in commands that run outside module mode.)
package giopatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// patch replaces old with new in a file of the Gio module (or, with
// module set, of that module, such as gioui.org/shader), or, with old
// empty, adds the file with new as its content. With all set it
// replaces every occurrence of old, of which there must be one at
// least; otherwise there must be exactly one.
type patch struct {
	file, old, new string
	module         string
	all            bool
}

// gioModule is the module patches are for when they don't name one.
const gioModule = "gioui.org"

func (p patch) modulePath() string {
	if p.module == "" {
		return gioModule
	}
	return p.module
}

// revision changes whenever the patches do, so cached copies made with
// older patches aren't used.
const revision = "26"

// androidPacing makes Android render at the display's refresh rate.
// Gio asks the Choreographer for the next frame only after presenting
// the current one; presenting blocks until a vsync, so the request
// misses the next one and a 120Hz display gets 60 frames a second.
// Asking before drawing catches it. A callback that arrives once the
// animation stopped is dropped instead of drawing a frame nobody asked
// for.
var androidPacing = []patch{
	{
		file: "app/os_android.go",
		old: `func (w *window) draw(env *C.JNIEnv, sync bool) {
	if !w.visible {
		return
	}
`,
		new: `func (w *window) draw(env *C.JNIEnv, sync bool) {
	if !w.visible {
		return
	}
	// giode: ask for the next frame before drawing this one, so the
	// request makes the next vsync.
	if !sync && !w.animating {
		return
	}
	wasAnimating := w.animating
	if wasAnimating {
		callVoidMethod(env, w.view, gioView.postFrameCallback)
	}
`,
	},
	{
		file: "app/os_android.go",
		old: `		Sync: sync,
	})
	if w.animating {
		callVoidMethod(env, w.view, gioView.postFrameCallback)
	}
`,
		new: `		Sync: sync,
	})
	if w.animating && !wasAnimating {
		callVoidMethod(env, w.view, gioView.postFrameCallback)
	}
`,
	},
}

// androidKeyRepeat keeps a held key repeating. After every edit Gio
// compares the snippet of text the keyboard was given with the
// editor's, and restarts the keyboard's input connection when they
// differ - which they do after any edit, because the editor moves its
// snippet window along with the text. Restarting cancels the
// keyboard's key repeat, so holding backspace deleted one character.
// The keyboard reads text on demand, so it only needs a restart when
// the text changed under it: not when one snippet lies within the
// other with the same text (the editor just moved its window), nor
// right after the keyboard's own edits (key events and input
// connection edits), which it knows - from the first one on.
var androidKeyRepeat = []patch{
	{
		file: "app/os_android.go",
		old: `func Java_org_gioui_GioView_onKeyEvent(env *C.JNIEnv, class C.jclass, handle C.jlong, keyCode, r C.jint, pressed C.jboolean, t C.jlong) {
	w := cgo.Handle(handle).Value().(*window)
`,
		new: `func Java_org_gioui_GioView_onKeyEvent(env *C.JNIEnv, class C.jclass, handle C.jlong, keyCode, r C.jint, pressed C.jboolean, t C.jlong) {
	w := cgo.Handle(handle).Value().(*window)
	giodeKeyboardEdit = time.Now()
`,
	},
	{
		file: "app/os_android.go",
		old: `func Java_org_gioui_GioView_imeReplace(env *C.JNIEnv, class C.jclass, handle C.jlong, start, end C.jint, jtext C.jstring) {
	w := cgo.Handle(handle).Value().(*window)
`,
		new: `func Java_org_gioui_GioView_imeReplace(env *C.JNIEnv, class C.jclass, handle C.jlong, start, end C.jint, jtext C.jstring) {
	w := cgo.Handle(handle).Value().(*window)
	giodeKeyboardEdit = time.Now()
`,
	},
	{
		file: "app/os_android.go",
		old: `		if old.Snippet != new.Snippet {
			callVoidMethod(env, w.view, gioView.restartInput)
			return
		}
`,
		new: `		if old.Snippet != new.Snippet && !snippetsAgree(old.Snippet, new.Snippet) && !giodeKeyboardEdited() {
			// giode: only when the text changed under the keyboard,
			// not by its own edits (a held key, a backspace): a
			// restart cancels its key repeat. The keyboard reads the
			// text on demand and learns the selection below.
			callVoidMethod(env, w.view, gioView.restartInput)
			return
		}
`,
	},
	{
		file: "app/os_android.go",
		old: `func (w *window) ShowTextInput(show bool) {
`,
		new: `// giodeKeyboardEdit is when the keyboard last edited the text: a key
// event or an input connection edit (giode).
var giodeKeyboardEdit time.Time

// giodeKeyboardEdited reports whether the keyboard edited the text a
// moment ago, as it does every few dozen milliseconds while a key is
// held: the editor's changes since are its own.
func giodeKeyboardEdited() bool {
	return time.Since(giodeKeyboardEdit) < time.Second
}

// snippetsAgree reports whether one snippet of the editor's text lies
// within the other with the same text: the editor only moved its
// window over text the keyboard already knows (giode).
func snippetsAgree(a, b key.Snippet) bool {
	ar, br := []rune(a.Text), []rune(b.Text)
	if (len(ar) == 0) != (len(br) == 0) {
		return false
	}
	as, bs := min(a.Start, a.End), min(b.Start, b.End)
	start, end := max(as, bs), min(as+len(ar), bs+len(br))
	if end-start != min(len(ar), len(br)) {
		return false
	}
	return string(ar[start-as:end-as]) == string(br[start-bs:end-bs])
}

func (w *window) ShowTextInput(show bool) {
`,
	},
}

// underlay lets giode.App draw caller-rendered GPU content (video, 3D)
// under the UI: the window calls a hook with the frame's render target
// before drawing the UI over it without clearing, with Gio's OpenGL
// backend restoring the GL state it changes, and can be told to prefer
// OpenGL where it would pick Direct3D. giode uses app.GiodeSetUnderlay
// behind the giode_gio build tag, which builds against this copy set.
var underlay = []patch{
	{
		file: "app/window.go",
		old: `func (w *Window) frame(frame *op.Ops, viewport image.Point) error {
`,
		new: `func (w *Window) frame(frame *op.Ops, viewport image.Point) error {
	// giode: an underlay draws first, then the UI over it, uncleared.
	if f := giodeUnderlay; f != nil {
		target, err := w.ctx.RenderTarget()
		if err != nil {
			return err
		}
		f(giodeTarget(target, viewport))
		if err := w.gpu.Frame(frame, target, viewport); err != nil {
			return err
		}
		if f := giodeAfterFrame; f != nil {
			// The finished frame, before it's presented: read back for
			// screenshots.
			f(giodeTarget(target, viewport))
		}
		return nil
	}
`,
	},
	{
		file: "app/window.go",
		old: `	if w.gpu != nil {
		w.ctx.Lock()
		w.gpu.Release()
`,
		new: `	if w.gpu != nil {
		w.ctx.Lock()
		if f := giodeUnderlayRelease; f != nil {
			// giode: the underlay frees its GPU resources while the
			// context is current, before it's destroyed.
			f()
		}
		w.gpu.Release()
`,
	},
	{
		file: "app/window.go",
		old:  `gpu, err := gpu.New(w.ctx.API())`,
		new:  `gpu, err := gpu.New(giodeAPI(w.ctx.API()))`,
	},
	{
		file: "app/window.go",
		old: `		if !e2.Valid() && w.gpu != nil {
			w.ctx.Lock()
			w.gpu.Release()
`,
		new: `		if !e2.Valid() && w.gpu != nil {
			w.ctx.Lock()
			if f := giodeUnderlayRelease; f != nil {
				// giode: the view is going away (the window closing, an
				// Android surface destroyed).
				f()
			}
			w.gpu.Release()
`,
	},
	{
		file: "app/d3d11_windows.go",
		old: `		initializer: func(w *window) (context, error) {
			hwnd, _, _ := w.HWND()
`,
		new: `		initializer: func(w *window) (context, error) {
			if giodeForceGL {
				return nil, fmt.Errorf("giode: OpenGL requested")
			}
			hwnd, _, _ := w.HWND()
`,
	},
	{
		file: "gpu/internal/opengl/opengl.go",
		old: `	savedState glState
	sharedCtx  bool
`,
		new: `	savedState glState
	sharedCtx  bool
	// giode: the capabilities foreign GL code may leave on that Gio
	// assumes are off, and their state before the frame.
	giodeCaps [4]bool
`,
	},
	{
		file: "gpu/internal/opengl/opengl.go",
		old: `	if b.sharedCtx {
		b.glstate = b.queryState()
		b.savedState = b.glstate
	}
`,
		new: `	if b.sharedCtx {
		b.glstate = b.queryState()
		b.savedState = b.glstate
		for i, c := range giodeCapEnums {
			b.giodeCaps[i] = b.funcs.IsEnabled(c)
			if b.giodeCaps[i] {
				b.funcs.Disable(c)
			}
		}
	}
`,
	},
	{
		file: "gpu/internal/opengl/opengl.go",
		old: `	if b.sharedCtx {
		b.restoreState(b.savedState)
	}`,
		new: `	if b.sharedCtx {
		b.restoreState(b.savedState)
		for i, c := range giodeCapEnums {
			if b.giodeCaps[i] {
				b.funcs.Enable(c)
			}
		}
	}`,
	},
	{
		file: "gpu/internal/opengl/giode_caps.go",
		new: `// Added by giode's Gio patches.

package opengl

import "gioui.org/internal/gl"

// giodeCapEnums are GL_SCISSOR_TEST, GL_DEPTH_TEST, GL_STENCIL_TEST
// and GL_CULL_FACE: Gio never enables them, so a shared context's
// other user leaving one on would clip or drop Gio's drawing.
var giodeCapEnums = [4]gl.Enum{0x0C11, 0x0B71, 0x0B90, 0x0B44}
`,
	},
	{
		file: "app/giode_underlay.go",
		new: `// Added by giode's Gio patches: the hooks behind giode.App's
// Config.Underlay and Config.Renderer.

package app

import "gioui.org/gpu"

// GiodeTarget describes a frame's render target to an underlay.
type GiodeTarget struct {
	// API is 1 for OpenGL (ES), 2 Metal, 3 Direct3D 11, 4 Vulkan.
	API int
	// Framebuffer is the OpenGL framebuffer object, 0 for the window's.
	Framebuffer uint32
	// Handle is the MTLTexture, the ID3D11RenderTargetView or the VkImage.
	Handle        uintptr
	Width, Height int
}

var (
	giodeUnderlay        func(GiodeTarget)
	giodeForceGL         bool
	giodeUnderlayRelease func()
	giodeAfterFrame      func(GiodeTarget)
)

// GiodeSetUnderlay sets the function drawing under the UI each frame,
// with the GPU context current, and whether to prefer OpenGL over
// Direct3D. Call it before creating windows.
func GiodeSetUnderlay(f func(GiodeTarget), forceGL bool) {
	giodeUnderlay, giodeForceGL = f, forceGL
}

// GiodeSetUnderlayHooks sets the functions run on the render thread,
// with the GPU context current: release before Gio releases its GPU
// resources (the window closes, its view goes away, or the context is
// lost and made again), afterFrame once the UI is drawn over the underlay, before
// the frame is presented. Call it before creating windows.
func GiodeSetUnderlayHooks(release func(), afterFrame func(GiodeTarget)) {
	giodeUnderlayRelease, giodeAfterFrame = release, afterFrame
}

// giodeAPI makes Gio's OpenGL backend save and restore the GL state
// around its frames when an underlay shares the context.
func giodeAPI(api gpu.API) gpu.API {
	if gl, ok := api.(gpu.OpenGL); ok && giodeUnderlay != nil {
		gl.Shared = true
		return gl
	}
	return api
}
`,
	},
	{
		file: "app/giode_target.go",
		new: `//go:build !js

// Added by giode's Gio patches.

package app

import (
	"image"
	"unsafe"

	"gioui.org/gpu"
)

func giodeTarget(t gpu.RenderTarget, size image.Point) GiodeTarget {
	g := GiodeTarget{Width: size.X, Height: size.Y}
	switch t := t.(type) {
	case gpu.OpenGLRenderTarget:
		g.API, g.Framebuffer = 1, uint32(t.V)
	case gpu.MetalRenderTarget:
		g.API, g.Handle = 2, t.Texture
	case gpu.Direct3D11RenderTarget:
		g.API, g.Handle = 3, uintptr(unsafe.Pointer(t.RenderTarget))
	case gpu.VulkanRenderTarget:
		g.API, g.Handle = 4, uintptr(t.Image)
	}
	return g
}
`,
	},
	{
		file: "app/giode_target_js.go",
		new: `// Added by giode's Gio patches.

package app

import (
	"image"

	"gioui.org/gpu"
)

func giodeTarget(t gpu.RenderTarget, size image.Point) GiodeTarget {
	return GiodeTarget{API: 1, Width: size.X, Height: size.Y}
}
`,
	},
}

// windowsMinimized makes Windows report minimized windows: Gio reads
// the window's placement on every position change, but takes a
// minimized window for a restored one, so Minimized never arrives and
// restoring from it changes nothing either.
var windowsMinimized = []patch{
	{
		file: "app/os_windows.go",
		old: `	switch {
	case p.IsMaximized() && style&windows.WS_OVERLAPPEDWINDOW != 0:
		w.config.Mode = Maximized
`,
		new: `	switch {
	case p.IsMinimized():
		// giode: minimized, and restored from it.
		w.config.Mode = Minimized
	case p.IsMaximized() && style&windows.WS_OVERLAPPEDWINDOW != 0:
		w.config.Mode = Maximized
`,
	},
}

// fileDrag delivers files dragged onto a Linux window, behind giode's
// Config.OnFileDrop and OnFileDrag: XDND on X11, wl_data_device's drag
// and drop on Wayland. Both offer text/uri-list; the hook gets the
// drag's position in pixels and, on drop, the list.
var fileDrag = []patch{
	{
		file: "app/giode_drag.go",
		new: `// Added by giode's Gio patches: files dragged onto the window.

package app

// Kinds of GiodeSetFileDrag's events.
const (
	GiodeDragEnter = 1 + iota
	GiodeDragOver
	GiodeDragLeave
	GiodeDragDrop
)

var giodeDrag func(kind int, x, y float32, uris string)

// GiodeSetFileDrag sets the function receiving file drags on X11 and
// Wayland windows: enter, over and leave with the position in pixels,
// then drop with the files' text/uri-list. It's called on Gio's event
// goroutine, or (a drop on Wayland) its own. Call it before creating
// windows: they accept drags only when it's set.
func GiodeSetFileDrag(f func(kind int, x, y float32, uris string)) {
	giodeDrag = f
}
`,
	},
	{
		file: "app/os_x11.go",
		old: `	wakeups chan struct{}
	handler x11EventHandler
`,
		new: `	wakeups chan struct{}
	handler x11EventHandler
	// giode: file drags (XDND).
	giodeXdnd giodeXdnd
`,
	},
	{
		file: "app/os_x11.go",
		old: `		case C.SelectionNotify:
			cevt := (*C.XSelectionEvent)(unsafe.Pointer(xev))
`,
		new: `		case C.SelectionNotify:
			cevt := (*C.XSelectionEvent)(unsafe.Pointer(xev))
			if w.giodeXdndSelection(unsafe.Pointer(cevt)) {
				break
			}
`,
	},
	{
		file: "app/os_x11.go",
		old: `			cevt := (*C.XClientMessageEvent)(unsafe.Pointer(xev))
			switch *(*C.long)(unsafe.Pointer(&cevt.data)) {
`,
		new: `			cevt := (*C.XClientMessageEvent)(unsafe.Pointer(xev))
			if w.giodeXdndMessage(unsafe.Pointer(cevt)) {
				break
			}
			switch *(*C.long)(unsafe.Pointer(&cevt.data)) {
`,
	},
	{
		file: "app/os_x11.go",
		old: `	// extensions
	C.XSetWMProtocols(dpy, win, &w.atoms.evDelWindow, 1)
`,
		new: `	// extensions
	C.XSetWMProtocols(dpy, win, &w.atoms.evDelWindow, 1)
	w.giodeXdndInit(unsafe.Pointer(dpy), uintptr(win))
`,
	},
	{
		file: "app/giode_xdnd_x11.go",
		new: `// Added by giode's Gio patches: XDND, file drags onto X11 windows.

//go:build ((linux && !android) || freebsd || openbsd) && !nox11

package app

/*
#cgo freebsd openbsd CFLAGS: -I/usr/X11R6/include -I/usr/local/include
#cgo freebsd openbsd LDFLAGS: -L/usr/X11R6/lib -L/usr/local/lib -lX11
#cgo linux pkg-config: x11

#include <stdlib.h>
#include <X11/Xlib.h>
#include <X11/Xatom.h>
*/
import "C"

import "unsafe"

// xdndVersion is the protocol version giode speaks.
const xdndVersion = 5

type giodeXdnd struct {
	dpy *C.Display
	win C.Window
	// source is the window dragging onto this one, 0 between drags.
	source  C.Window
	version int
	accept  bool
	entered bool
	x, y    float32
	atoms   struct {
		aware, enter, position, status, leave, drop, finished,
		selection, typeList, actionCopy, uriList, property C.Atom
	}
}

func (w *x11Window) giodeXdndInit(dpy unsafe.Pointer, win uintptr) {
	if giodeDrag == nil {
		return
	}
	d := &w.giodeXdnd
	d.dpy, d.win = (*C.Display)(dpy), C.Window(win)
	atom := func(name string) C.Atom {
		c := C.CString(name)
		defer C.free(unsafe.Pointer(c))
		return C.XInternAtom(d.dpy, c, C.False)
	}
	a := &d.atoms
	a.aware, a.enter, a.position, a.status = atom("XdndAware"), atom("XdndEnter"), atom("XdndPosition"), atom("XdndStatus")
	a.leave, a.drop, a.finished, a.selection = atom("XdndLeave"), atom("XdndDrop"), atom("XdndFinished"), atom("XdndSelection")
	a.typeList, a.actionCopy, a.uriList = atom("XdndTypeList"), atom("XdndActionCopy"), atom("text/uri-list")
	a.property = atom("GIODE_XDND")
	version := C.long(xdndVersion)
	C.XChangeProperty(d.dpy, d.win, a.aware, C.XA_ATOM, 32, C.PropModeReplace, (*C.uchar)(unsafe.Pointer(&version)), 1)
}

// giodeXdndMessage handles an XDND client message, reporting whether
// it was one.
func (w *x11Window) giodeXdndMessage(p unsafe.Pointer) bool {
	d := &w.giodeXdnd
	ev := (*C.XClientMessageEvent)(p)
	if d.atoms.aware == 0 || ev.format != 32 {
		return false
	}
	l := (*[5]C.long)(unsafe.Pointer(&ev.data))
	a := &d.atoms
	switch ev.message_type {
	case a.enter:
		d.source, d.version, d.entered, d.accept = C.Window(l[0]), int(l[1]>>24), false, false
		types := []C.Atom{C.Atom(l[2]), C.Atom(l[3]), C.Atom(l[4])}
		if l[1]&1 != 0 {
			types = d.typeList()
		}
		for _, t := range types {
			if t == a.uriList {
				d.accept = true
			}
		}
	case a.position:
		if C.Window(l[0]) != d.source {
			return true
		}
		var x, y C.int
		var child C.Window
		C.XTranslateCoordinates(d.dpy, C.XDefaultRootWindow(d.dpy), d.win, C.int(l[2]>>16), C.int(l[2]&0xffff), &x, &y, &child)
		d.x, d.y = float32(x), float32(y)
		var status [5]C.long
		status[0] = C.long(d.win)
		if d.accept {
			kind := GiodeDragOver
			if !d.entered {
				d.entered, kind = true, GiodeDragEnter
			}
			giodeDrag(kind, d.x, d.y, "")
			status[1] = 1 | 2 // accepted; send every position
			status[4] = C.long(a.actionCopy)
		}
		d.send(a.status, status)
	case a.leave:
		if C.Window(l[0]) != d.source {
			return true
		}
		if d.entered {
			giodeDrag(GiodeDragLeave, d.x, d.y, "")
		}
		d.source, d.entered = 0, false
	case a.drop:
		if C.Window(l[0]) != d.source {
			return true
		}
		if !d.accept {
			d.finish(false)
			return true
		}
		t := C.Time(C.CurrentTime)
		if d.version >= 1 {
			t = C.Time(l[2])
		}
		C.XConvertSelection(d.dpy, a.selection, a.uriList, a.property, d.win, t)
		C.XFlush(d.dpy)
	default:
		return false
	}
	return true
}

// giodeXdndSelection reads a dropped uri-list, reporting whether the
// event was the drop's.
func (w *x11Window) giodeXdndSelection(p unsafe.Pointer) bool {
	d := &w.giodeXdnd
	ev := (*C.XSelectionEvent)(p)
	if d.atoms.aware == 0 || ev.selection != d.atoms.selection {
		return false
	}
	var uris string
	if ev.property != C.None {
		var typ C.Atom
		var format C.int
		var n, after C.ulong
		var data *C.uchar
		if C.XGetWindowProperty(d.dpy, d.win, d.atoms.property, 0, 1<<24, C.True, C.AnyPropertyType, &typ, &format, &n, &after, &data) == C.Success && data != nil {
			if format == 8 {
				uris = C.GoStringN((*C.char)(unsafe.Pointer(data)), C.int(n))
			}
			C.XFree(unsafe.Pointer(data))
		}
	}
	if d.source != 0 {
		giodeDrag(GiodeDragDrop, d.x, d.y, uris)
		d.finish(uris != "")
	}
	return true
}

// typeList reads the source's XdndTypeList, for drags of more than
// three types.
func (d *giodeXdnd) typeList() []C.Atom {
	var typ C.Atom
	var format C.int
	var n, after C.ulong
	var data *C.uchar
	if C.XGetWindowProperty(d.dpy, d.source, d.atoms.typeList, 0, 1024, C.False, C.XA_ATOM, &typ, &format, &n, &after, &data) != C.Success || data == nil {
		return nil
	}
	defer C.XFree(unsafe.Pointer(data))
	if format != 32 {
		return nil
	}
	// Format 32 properties are arrays of C longs.
	longs := unsafe.Slice((*C.long)(unsafe.Pointer(data)), int(n))
	types := make([]C.Atom, len(longs))
	for i, v := range longs {
		types[i] = C.Atom(v)
	}
	return types
}

func (d *giodeXdnd) finish(ok bool) {
	var l [5]C.long
	l[0] = C.long(d.win)
	if ok {
		l[1] = 1
		l[2] = C.long(d.atoms.actionCopy)
	}
	d.send(d.atoms.finished, l)
	d.source, d.entered = 0, false
}

func (d *giodeXdnd) send(typ C.Atom, l [5]C.long) {
	var xev C.XEvent
	ev := (*C.XClientMessageEvent)(unsafe.Pointer(&xev))
	ev._type = C.ClientMessage
	ev.display = d.dpy
	ev.window = d.source
	ev.message_type = typ
	ev.format = 32
	*(*[5]C.long)(unsafe.Pointer(&ev.data)) = l
	C.XSendEvent(d.dpy, d.source, C.False, C.NoEventMask, &xev)
	C.XFlush(d.dpy)
}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `	// content is the data belonging to source.
	content []byte
}
`,
		new: `	// content is the data belonging to source.
	content []byte

	// giode: the file drag over one of the windows.
	giodeDnd giodeDnd
}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `		if o == s.clipboard {
			continue
		}
`,
		new: `		if o == s.clipboard || o == s.giodeDnd.offer {
			continue
		}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `	s := callbackLoad(data).(*wlSeat)
	s.serial = serial
	s.flushOffers()
}
`,
		new: `	s := callbackLoad(data).(*wlSeat)
	s.serial = serial
	s.giodeDndEnter(serial, surf, x, y, id)
	s.flushOffers()
}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `func gio_onDataOfferAction(data unsafe.Pointer, offer *C.struct_wl_data_offer, act C.uint32_t) {
}
`,
		new: `func gio_onDataOfferAction(data unsafe.Pointer, offer *C.struct_wl_data_offer, act C.uint32_t) {
	if s := callbackLoad(data).(*wlSeat); offer == s.giodeDnd.offer {
		s.giodeDnd.action = act
	}
}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `func gio_onDataDeviceLeave(data unsafe.Pointer, dataDev *C.struct_wl_data_device) {
}
`,
		new: `func gio_onDataDeviceLeave(data unsafe.Pointer, dataDev *C.struct_wl_data_device) {
	callbackLoad(data).(*wlSeat).giodeDndLeave()
}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `func gio_onDataDeviceMotion(data unsafe.Pointer, dataDev *C.struct_wl_data_device, t C.uint32_t, x, y C.wl_fixed_t) {
}
`,
		new: `func gio_onDataDeviceMotion(data unsafe.Pointer, dataDev *C.struct_wl_data_device, t C.uint32_t, x, y C.wl_fixed_t) {
	callbackLoad(data).(*wlSeat).giodeDndMotion(x, y)
}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `func gio_onDataDeviceDrop(data unsafe.Pointer, dataDev *C.struct_wl_data_device) {
}
`,
		new: `func gio_onDataDeviceDrop(data unsafe.Pointer, dataDev *C.struct_wl_data_device) {
	callbackLoad(data).(*wlSeat).giodeDndDrop()
}
`,
	},
	{
		file: "app/giode_dnd_wayland.go",
		new: `// Added by giode's Gio patches: file drags onto Wayland windows.

//go:build ((linux && !android) || freebsd) && !nowayland

package app

/*
#cgo linux pkg-config: wayland-client
#cgo freebsd LDFLAGS: -lwayland-client
#cgo freebsd CFLAGS: -I/usr/local/include

#include <stdlib.h>
#include <wayland-client.h>
*/
import "C"

import (
	"io"
	"os"
	"time"
	"unsafe"
)

const uriListMime = "text/uri-list"

type giodeDnd struct {
	offer  *C.struct_wl_data_offer
	win    *window
	action C.uint32_t
	x, y   float32
}

func (s *wlSeat) giodeDndEnter(serial C.uint32_t, surf *C.struct_wl_surface, x, y C.wl_fixed_t, id *C.struct_wl_data_offer) {
	s.giodeDndLeave()
	if giodeDrag == nil || id == nil || surf == nil {
		return
	}
	v, _ := callbackMap.Load(unsafe.Pointer(surf))
	w, ok := v.(*window)
	if !ok {
		return
	}
	found := false
	for _, m := range s.offers[id] {
		if m == uriListMime {
			found = true
		}
	}
	if !found {
		C.wl_data_offer_accept(id, serial, nil)
		return
	}
	mime := C.CString(uriListMime)
	defer C.free(unsafe.Pointer(mime))
	C.wl_data_offer_accept(id, serial, mime)
	if C.wl_proxy_get_version((*C.struct_wl_proxy)(unsafe.Pointer(id))) >= 3 {
		C.wl_data_offer_set_actions(id, C.WL_DATA_DEVICE_MANAGER_DND_ACTION_COPY, C.WL_DATA_DEVICE_MANAGER_DND_ACTION_COPY)
	}
	s.giodeDnd = giodeDnd{offer: id, win: w}
	s.giodeDndMove(x, y)
	giodeDrag(GiodeDragEnter, s.giodeDnd.x, s.giodeDnd.y, "")
}

func (s *wlSeat) giodeDndMove(x, y C.wl_fixed_t) {
	scale := float32(s.giodeDnd.win.scale)
	s.giodeDnd.x, s.giodeDnd.y = fromFixed(x)*scale, fromFixed(y)*scale
}

func (s *wlSeat) giodeDndMotion(x, y C.wl_fixed_t) {
	if s.giodeDnd.offer == nil {
		return
	}
	s.giodeDndMove(x, y)
	giodeDrag(GiodeDragOver, s.giodeDnd.x, s.giodeDnd.y, "")
}

func (s *wlSeat) giodeDndLeave() {
	d := s.giodeDnd
	if d.offer == nil {
		return
	}
	s.giodeDnd = giodeDnd{}
	giodeDrag(GiodeDragLeave, d.x, d.y, "")
	delete(s.offers, d.offer)
	callbackDelete(unsafe.Pointer(d.offer))
	C.wl_data_offer_destroy(d.offer)
}

// giodeDndDrop reads the dropped uri-list on its own goroutine: the
// source writes it after Gio's event loop goes back to dispatching.
func (s *wlSeat) giodeDndDrop() {
	d := s.giodeDnd
	if d.offer == nil {
		return
	}
	s.giodeDnd = giodeDnd{}
	delete(s.offers, d.offer)
	r, w, err := os.Pipe()
	if err != nil {
		giodeDrag(GiodeDragLeave, d.x, d.y, "")
		return
	}
	mime := C.CString(uriListMime)
	C.wl_data_offer_receive(d.offer, mime, C.int(w.Fd()))
	C.free(unsafe.Pointer(mime))
	w.Close()
	C.wl_display_flush(s.disp.disp)
	finish := C.wl_proxy_get_version((*C.struct_wl_proxy)(unsafe.Pointer(d.offer))) >= 3 && d.action != 0
	go func() {
		defer r.Close()
		r.SetReadDeadline(time.Now().Add(10 * time.Second))
		data, _ := io.ReadAll(io.LimitReader(r, 16<<20))
		giodeDrag(GiodeDragDrop, d.x, d.y, string(data))
		if finish {
			C.wl_data_offer_finish(d.offer)
		}
		callbackDelete(unsafe.Pointer(d.offer))
		C.wl_data_offer_destroy(d.offer)
		C.wl_display_flush(s.disp.disp)
	}()
}
`,
	},
}

// windowsFullscreen makes a fullscreen Windows window a popup covering
// its monitor. Gio removed the frame and showed the window maximized,
// and Windows draws the taskbar over a maximized window, even one
// covering the whole screen. Leaving fullscreen restores the window's
// earlier place and state.
var windowsFullscreen = []patch{
	{
		file: "app/os_windows.go",
		old: `	frameDims image.Point
	loop      *eventLoop
}
`,
		new: `	frameDims image.Point
	loop      *eventLoop
	// giode: whether the window is fullscreen (a popup), and its
	// placement before.
	giodeFullscreen bool
	giodePlacement  windows.WindowPlacement
}

// giodeWSPopup is WS_POPUP.
const giodeWSPopup = 0x80000000
`,
	},
	{
		file: "app/os_windows.go",
		old: `	case p.IsMinimized():
		// giode: minimized, and restored from it.
		w.config.Mode = Minimized
`,
		new: `	case p.IsMinimized():
		// giode: minimized, and restored from it.
		w.config.Mode = Minimized
	case w.giodeFullscreen:
		// giode: a fullscreen window is a popup, not maximized.
		w.config.Mode = Fullscreen
`,
	},
	{
		file: "app/os_windows.go",
		old: `	case Fullscreen:
		swpStyle |= windows.SWP_NOMOVE | windows.SWP_NOSIZE
		showMode = windows.SW_SHOWMAXIMIZED
	}
`,
		new: `	case Fullscreen:
		// giode: a popup covering the monitor.
		if !w.giodeFullscreen {
			w.giodePlacement = windows.GetWindowPlacement(w.hwnd)
			w.giodeFullscreen = true
		}
		style = style&^windows.WS_MAXIMIZE | giodeWSPopup
		mi := windows.GetMonitorInfo(w.hwnd)
		x, y = mi.Monitor.Left, mi.Monitor.Top
		width, height = mi.Monitor.Right-mi.Monitor.Left, mi.Monitor.Bottom-mi.Monitor.Top
		swpStyle &^= windows.SWP_NOZORDER
		if !cnf.TopMost {
			hwndAfter = windows.HWND_TOP
		}
		showMode = windows.SW_SHOWNORMAL
	}
	giodeLeaving := w.giodeFullscreen && cnf.Mode != Fullscreen
	if giodeLeaving {
		style &^= giodeWSPopup
		w.giodeFullscreen = false
	}
`,
	},
	{
		file: "app/os_windows.go",
		old: `	windows.ShowWindow(w.hwnd, showMode)
}
`,
		new: `	windows.ShowWindow(w.hwnd, showMode)
	switch {
	case cnf.Mode == Fullscreen:
		// giode: again after ShowWindow, which puts a window that was
		// maximized back in its normal place.
		windows.SetWindowPos(w.hwnd, hwndAfter, x, y, width, height, swpStyle)
	case giodeLeaving && (cnf.Mode == Windowed || cnf.Mode == Maximized):
		// giode: back where, and as, the window was before.
		windows.SetWindowPlacement(w.hwnd, &w.giodePlacement)
		if cnf.Mode == Maximized {
			windows.ShowWindow(w.hwnd, windows.SW_SHOWMAXIMIZED)
		}
	}
}
`,
	},
}

// macosFullscreen fixes leaving (and entering) fullscreen on macOS.
// Configure read the window's style mask, toggled fullscreen - which
// starts AppKit's animated transition - and then wrote the mask it
// read back, so leaving fullscreen set the fullscreen bit again in the
// middle of leaving (AppKit allows only toggleFullScreen: to change
// it). It also resized the window during the transition. And the mode
// was read again only when the window drew, so once a transition
// ended a window that wasn't drawing (a paused player) kept reporting
// the old mode. Also, TopMost turned off left the window floating.
var macosFullscreen = []patch{
	{
		file: "app/os_macos.go",
		old: `	scale  float32
	config Config
`,
		new: `	scale  float32
	config Config
	// giode: a fullscreen transition is running.
	giodeFSTransition bool
`,
	},
	{
		file: "app/os_macos.go",
		old: `		w.setTitle(cnf.Title)
		if C.isWindowZoomed(window) == 0 {
			C.zoomWindow(window)
		}
`,
		new: `		w.setTitle(cnf.Title)
		// giode: not while leaving fullscreen.
		if !fullscreen && !w.giodeFSTransition && C.isWindowZoomed(window) == 0 {
			C.zoomWindow(window)
		}
`,
	},
	{
		file: "app/os_macos.go",
		old: `		w.setTitle(cnf.Title)
		w.config.Size = cnf.Size
		cnf.Size = cnf.Size.Div(int(screenScale))
		C.setSize(window, C.CGFloat(cnf.Size.X), C.CGFloat(cnf.Size.Y))
		w.config.MinSize = cnf.MinSize
		cnf.MinSize = cnf.MinSize.Div(int(screenScale))
		C.setMinSize(window, C.CGFloat(cnf.MinSize.X), C.CGFloat(cnf.MinSize.Y))
		w.config.MaxSize = cnf.MaxSize
		cnf.MaxSize = cnf.MaxSize.Div(int(screenScale))
		if cnf.MaxSize != (image.Point{}) {
			C.setMaxSize(window, C.CGFloat(cnf.MaxSize.X), C.CGFloat(cnf.MaxSize.Y))
		}
		if C.isWindowZoomed(window) != 0 {
			C.zoomWindow(window)
		}
`,
		new: `		w.setTitle(cnf.Title)
		// giode: the window isn't resized while it's fullscreen or
		// changing to or from it: AppKit restores its frame itself.
		resize := !fullscreen && !w.giodeFSTransition
		w.config.Size = cnf.Size
		cnf.Size = cnf.Size.Div(int(screenScale))
		if resize {
			C.setSize(window, C.CGFloat(cnf.Size.X), C.CGFloat(cnf.Size.Y))
		}
		w.config.MinSize = cnf.MinSize
		cnf.MinSize = cnf.MinSize.Div(int(screenScale))
		if resize {
			C.setMinSize(window, C.CGFloat(cnf.MinSize.X), C.CGFloat(cnf.MinSize.Y))
		}
		w.config.MaxSize = cnf.MaxSize
		cnf.MaxSize = cnf.MaxSize.Div(int(screenScale))
		if resize && cnf.MaxSize != (image.Point{}) {
			C.setMaxSize(window, C.CGFloat(cnf.MaxSize.X), C.CGFloat(cnf.MaxSize.Y))
		}
		if resize && C.isWindowZoomed(window) != 0 {
			C.zoomWindow(window)
		}
`,
	},
	{
		file: "app/os_macos.go",
		old: `	if cnf.TopMost {
		C.setWindowLevel(window, C.NSFloatingWindowLevel)
	}
	C.setWindowTitlebarAppearsTransparent(window, barTrans)
	C.setWindowTitleVisibility(window, titleVis)
	C.setWindowStyleMask(window, mask)
`,
		new: `	if cnf.TopMost {
		C.setWindowLevel(window, C.NSFloatingWindowLevel)
	} else {
		// giode: and back.
		C.setWindowLevel(window, C.NSNormalWindowLevel)
	}
	C.setWindowTitlebarAppearsTransparent(window, barTrans)
	C.setWindowTitleVisibility(window, titleVis)
	// giode: only toggleFullScreen: changes the fullscreen bit; keep
	// the one the window has now, after any toggle above.
	mask = mask&^C.NSWindowStyleMaskFullScreen | C.getWindowStyleMask(window)&C.NSWindowStyleMaskFullScreen
	C.setWindowStyleMask(window, mask)
`,
	},
	{
		file: "app/os_macos.m",
		old: `- (void)windowWillEnterFullScreen:(NSNotification *)notification {
	NSWindow *window = (NSWindow *)[notification object];
  GioView *view = (GioView *)window.contentView;
	gio_onDraw(view.handle);
}
- (void)windowWillExitFullScreen:(NSNotification *)notification {
	NSWindow *window = (NSWindow *)[notification object];
  GioView *view = (GioView *)window.contentView;
	gio_onDraw(view.handle);
}
`,
		new: `- (void)windowWillEnterFullScreen:(NSNotification *)notification {
	NSWindow *window = (NSWindow *)[notification object];
  GioView *view = (GioView *)window.contentView;
	gio_giodeFullscreenTransition(view.handle, 1);
	gio_onDraw(view.handle);
}
- (void)windowWillExitFullScreen:(NSNotification *)notification {
	NSWindow *window = (NSWindow *)[notification object];
  GioView *view = (GioView *)window.contentView;
	gio_giodeFullscreenTransition(view.handle, 1);
	gio_onDraw(view.handle);
}
// giode: the transition is over; drawing reads the mode again and
// reports it, even in a window that wasn't going to draw.
- (void)windowDidEnterFullScreen:(NSNotification *)notification {
	NSWindow *window = (NSWindow *)[notification object];
  GioView *view = (GioView *)window.contentView;
	gio_giodeFullscreenTransition(view.handle, 0);
	gio_onDraw(view.handle);
}
- (void)windowDidExitFullScreen:(NSNotification *)notification {
	NSWindow *window = (NSWindow *)[notification object];
  GioView *view = (GioView *)window.contentView;
	gio_giodeFullscreenTransition(view.handle, 0);
	gio_onDraw(view.handle);
}
- (void)windowDidFailToEnterFullScreen:(NSWindow *)window {
  GioView *view = (GioView *)window.contentView;
	gio_giodeFullscreenTransition(view.handle, 0);
	gio_onDraw(view.handle);
}
- (void)windowDidFailToExitFullScreen:(NSWindow *)window {
  GioView *view = (GioView *)window.contentView;
	gio_giodeFullscreenTransition(view.handle, 0);
	gio_onDraw(view.handle);
}
`,
	},
	{
		file: "app/giode_fullscreen_macos.go",
		new: `// Added by giode's Gio patches: fullscreen transitions on macOS.

//go:build darwin && !ios

package app

/*
#include <stdint.h>
*/
import "C"

//export gio_giodeFullscreenTransition
func gio_giodeFullscreenTransition(h C.uintptr_t, active C.int) {
	windowFor(h).giodeFSTransition = active != 0
}
`,
	},
}

// inject lets giode's MCP server deliver pointer and key events as the
// platform would, for its ui_pointer and ui_key tools.
var inject = []patch{
	{
		file: "app/giode_inject.go",
		new: `// Added by giode's Gio patches: input from automation.

package app

import "gioui.org/io/event"

// GiodeInject delivers e - a pointer.Event, key.Event or key.EditEvent,
// in window pixels - to the window's input as if the platform had, on
// the window's event thread, and waits for it to be handled. Don't
// call it from the goroutine handling the window's events.
func (w *Window) GiodeInject(e event.Event) {
	if w.driver == nil {
		return
	}
	w.Run(func() {
		if w.driver == nil {
			return
		}
		w.processEvent(e)
		w.Invalidate()
	})
}
`,
	},
}

// Android is the set of patches for Android builds.
var Android = append(append([]patch{}, androidPacing...), androidKeyRepeat...)

// dragSource drags out of Linux windows (giode's Draggable.Export):
// app.GiodeStartDrag starts the system's drag of files and text when
// the pointer leaves the window with the button held - an XDND source
// on X11, wl_data_device.start_drag on Wayland. It builds on fileDrag.
var dragSource = []patch{
	{file: "app/giode_dragsrc.go", new: `// Added by giode's Gio patches: dragging out of the window.

package app

import (
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
)

// giodeDragReq is a drag waiting for the window's event goroutine.
type giodeDragReq struct {
	files []string
	text  string
	done  func(dropped bool)
}

// giodeDragWin is the window drags start from: the X11 or Wayland
// window whose event loop dispatched last.
type giodeDragWin interface{ Invalidate() }

var (
	giodeDragMu      sync.Mutex
	giodeDragPending *giodeDragReq
	giodeDragWindow  atomic.Pointer[giodeDragWin]
)

// GiodeStartDrag starts the system's drag and drop of files (local
// paths) and text from the window, as the pointer leaves it with the
// button held: XDND on X11, wl_data_device on Wayland. It reports
// whether there's a window to start it from; done runs once the drag
// ends, on Gio's event goroutine, with whether another application
// took the drop.
func GiodeStartDrag(files []string, text string, done func(dropped bool)) bool {
	p := giodeDragWindow.Load()
	if p == nil {
		return false
	}
	giodeDragMu.Lock()
	giodeDragPending = &giodeDragReq{files: files, text: text, done: done}
	giodeDragMu.Unlock()
	(*p).Invalidate()
	return true
}

// giodeDragFrom records w as the window drags start from.
func giodeDragFrom(w giodeDragWin) {
	if p := giodeDragWindow.Load(); p == nil || *p != w {
		giodeDragWindow.Store(&w)
	}
}

// giodeTakeDrag returns the drag waiting to start, if any.
func giodeTakeDrag() *giodeDragReq {
	giodeDragMu.Lock()
	defer giodeDragMu.Unlock()
	r := giodeDragPending
	giodeDragPending = nil
	return r
}

// giodeURIList is the text/uri-list of paths.
func giodeURIList(paths []string) string {
	var b strings.Builder
	for _, p := range paths {
		b.WriteString((&url.URL{Scheme: "file", Path: p}).String())
		b.WriteString("\r\n")
	}
	return b.String()
}
`},
	{file: "app/giode_dragsrc_x11.go", new: `// Added by giode's Gio patches: XDND, dragging out of X11 windows.

//go:build ((linux && !android) || freebsd || openbsd) && !nox11

package app

/*
#cgo freebsd openbsd CFLAGS: -I/usr/X11R6/include -I/usr/local/include
#cgo freebsd openbsd LDFLAGS: -L/usr/X11R6/lib -L/usr/local/lib -lX11
#cgo linux pkg-config: x11

#include <stdlib.h>
#include <X11/Xlib.h>
#include <X11/Xatom.h>
#include <X11/keysym.h>

// Windows of other clients can go away while the drag looks at them:
// their errors are ignored rather than ending the process.
static int giodeIgnoreXError(Display *d, XErrorEvent *e) { return 0; }
static XErrorHandler giodeIgnoreXErrors(void) { return XSetErrorHandler(giodeIgnoreXError); }
*/
import "C"

import "unsafe"

type giodeX11Src struct {
	// req is the drag in progress, nil between drags. uris and text
	// stay after it, for a target reading them late.
	req        *giodeDragReq
	uris, text string
	types      []C.Atom
	target     C.Window
	version    int
	accepted   bool
	atoms      struct {
		aware, enter, position, status, leave, drop, finished, selection,
		typeList, copy, uriList, utf8, plain, plainUTF8, targets C.Atom
	}
}

// giodeDragStart starts a requested drag; it runs at the top of every
// dispatch.
func (w *x11Window) giodeDragStart() {
	giodeDragFrom(w)
	r := giodeTakeDrag()
	if r == nil {
		return
	}
	s := &w.giodeSrc
	if s.req != nil {
		w.giodeSrcEnd(false)
	}
	if w.x == nil {
		r.done(false)
		return
	}
	a := &s.atoms
	if a.aware == 0 {
		a.aware, a.enter, a.position, a.status = w.atom("XdndAware", false), w.atom("XdndEnter", false), w.atom("XdndPosition", false), w.atom("XdndStatus", false)
		a.leave, a.drop, a.finished, a.selection = w.atom("XdndLeave", false), w.atom("XdndDrop", false), w.atom("XdndFinished", false), w.atom("XdndSelection", false)
		a.typeList, a.copy, a.uriList, a.targets = w.atom("XdndTypeList", false), w.atom("XdndActionCopy", false), w.atom("text/uri-list", false), w.atom("TARGETS", false)
		a.utf8, a.plain, a.plainUTF8 = w.atom("UTF8_STRING", false), w.atom("text/plain", false), w.atom("text/plain;charset=utf-8", false)
	}
	s.req, s.uris, s.text, s.types = r, giodeURIList(r.files), r.text, nil
	if len(r.files) > 0 {
		s.types = append(s.types, a.uriList)
	}
	if r.text != "" {
		s.types = append(s.types, a.utf8, a.plainUTF8, a.plain)
	}
	s.target, s.accepted = 0, false
	C.XSetSelectionOwner(w.x, a.selection, w.xw, C.CurrentTime)
	longs := make([]C.long, len(s.types))
	for i, t := range s.types {
		longs[i] = C.long(t)
	}
	if len(longs) > 0 {
		C.XChangeProperty(w.x, w.xw, a.typeList, C.XA_ATOM, 32, C.PropModeReplace, (*C.uchar)(unsafe.Pointer(&longs[0])), C.int(len(longs)))
	}
	C.XGrabPointer(w.x, w.xw, C.False, C.ButtonReleaseMask|C.PointerMotionMask, C.GrabModeAsync, C.GrabModeAsync, C.None, C.None, C.CurrentTime)
	var root, child C.Window
	var rx, ry, x, y C.int
	var mask C.uint
	C.XQueryPointer(w.x, w.xw, &root, &child, &rx, &ry, &x, &y, &mask)
	w.giodeSrcMotion(rx, ry, C.CurrentTime)
}

// giodeDragSource handles an event for the drag, reporting whether it
// took it from Gio.
func (w *x11Window) giodeDragSource(p unsafe.Pointer) bool {
	s := &w.giodeSrc
	a := &s.atoms
	if a.aware == 0 {
		return false
	}
	switch (*C.XAnyEvent)(p)._type {
	case C.MotionNotify:
		if s.req == nil {
			return false
		}
		m := (*C.XMotionEvent)(p)
		w.giodeSrcMotion(m.x_root, m.y_root, m.time)
		return true
	case C.ButtonRelease:
		b := (*C.XButtonEvent)(p)
		if s.req == nil || b.button != C.Button1 {
			return false
		}
		C.XUngrabPointer(w.x, b.time)
		if s.target != 0 && s.accepted {
			var l [5]C.long
			l[0] = C.long(w.xw)
			l[2] = C.long(b.time)
			w.giodeSrcSend(a.drop, l)
			w.giodeSrcEnd(true)
		} else {
			w.giodeSrcLeave()
			w.giodeSrcEnd(false)
		}
		// Gio sees the release too: the press it started is over.
		return false
	case C.KeyPress:
		k := (*C.XKeyEvent)(p)
		if s.req == nil || C.XLookupKeysym(k, 0) != C.XK_Escape {
			return false
		}
		C.XUngrabPointer(w.x, k.time)
		w.giodeSrcLeave()
		w.giodeSrcEnd(false)
		return true
	case C.ClientMessage:
		ev := (*C.XClientMessageEvent)(p)
		if ev.format != 32 {
			return false
		}
		l := (*[5]C.long)(unsafe.Pointer(&ev.data))
		switch ev.message_type {
		case a.status:
			if s.req != nil && C.Window(l[0]) == s.target {
				s.accepted = l[1]&1 != 0
			}
			return true
		case a.finished:
			return true
		}
	case C.SelectionRequest:
		ev := (*C.XSelectionRequestEvent)(p)
		if ev.selection != a.selection {
			return false
		}
		w.giodeSrcAnswer(ev)
		return true
	}
	return false
}

// giodeSrcMotion follows the pointer at root position x, y to the XDND
// window under it.
func (w *x11Window) giodeSrcMotion(x, y C.int, t C.Time) {
	s := &w.giodeSrc
	target, version := w.giodeXdndTarget(x, y)
	if target == w.xw {
		// Back over the window it started from: nothing to drop on.
		target = 0
	}
	if target != s.target {
		w.giodeSrcLeave()
		s.target, s.version, s.accepted = target, min(version, 5), false
		if target != 0 {
			var l [5]C.long
			l[0] = C.long(w.xw)
			l[1] = C.long(s.version) << 24
			if len(s.types) > 3 {
				l[1] |= 1
			}
			for i := 0; i < 3 && i < len(s.types); i++ {
				l[2+i] = C.long(s.types[i])
			}
			w.giodeSrcSend(s.atoms.enter, l)
		}
	}
	if target == 0 {
		return
	}
	var l [5]C.long
	l[0] = C.long(w.xw)
	l[2] = C.long(x)<<16 | C.long(y)&0xffff
	l[3] = C.long(t)
	l[4] = C.long(s.atoms.copy)
	w.giodeSrcSend(s.atoms.position, l)
}

// giodeXdndTarget finds the window under root position x, y that
// speaks XDND, and its version.
func (w *x11Window) giodeXdndTarget(x, y C.int) (C.Window, int) {
	old := C.giodeIgnoreXErrors()
	defer func() {
		C.XSync(w.x, C.False)
		C.XSetErrorHandler(old)
	}()
	root := C.XDefaultRootWindow(w.x)
	win := root
	for range 32 {
		var cx, cy C.int
		var child C.Window
		if C.XTranslateCoordinates(w.x, root, win, x, y, &cx, &cy, &child) == 0 {
			return 0, 0
		}
		if win != root {
			if v := w.giodeXdndVersion(win); v > 0 {
				return win, v
			}
		}
		if child == C.None {
			return 0, 0
		}
		win = child
	}
	return 0, 0
}

// giodeXdndVersion is win's XdndAware version, 0 without one.
func (w *x11Window) giodeXdndVersion(win C.Window) int {
	var typ C.Atom
	var format C.int
	var n, after C.ulong
	var data *C.uchar
	if C.XGetWindowProperty(w.x, win, w.giodeSrc.atoms.aware, 0, 1, C.False, C.XA_ATOM, &typ, &format, &n, &after, &data) != C.Success || data == nil {
		return 0
	}
	defer C.XFree(unsafe.Pointer(data))
	if format != 32 || n < 1 {
		return 0
	}
	return int(*(*C.long)(unsafe.Pointer(data)))
}

func (w *x11Window) giodeSrcLeave() {
	s := &w.giodeSrc
	if s.target == 0 {
		return
	}
	var l [5]C.long
	l[0] = C.long(w.xw)
	w.giodeSrcSend(s.atoms.leave, l)
	s.target = 0
}

func (w *x11Window) giodeSrcEnd(dropped bool) {
	s := &w.giodeSrc
	r := s.req
	s.req, s.target, s.accepted = nil, 0, false
	if r != nil && r.done != nil {
		r.done(dropped)
	}
}

func (w *x11Window) giodeSrcSend(typ C.Atom, l [5]C.long) {
	old := C.giodeIgnoreXErrors()
	var xev C.XEvent
	ev := (*C.XClientMessageEvent)(unsafe.Pointer(&xev))
	ev._type = C.ClientMessage
	ev.display = w.x
	ev.window = w.giodeSrc.target
	ev.message_type = typ
	ev.format = 32
	*(*[5]C.long)(unsafe.Pointer(&ev.data)) = l
	C.XSendEvent(w.x, w.giodeSrc.target, C.False, C.NoEventMask, &xev)
	C.XSync(w.x, C.False)
	C.XSetErrorHandler(old)
}

// giodeSrcAnswer gives a target the dragged data.
func (w *x11Window) giodeSrcAnswer(ev *C.XSelectionRequestEvent) {
	s := &w.giodeSrc
	a := &s.atoms
	prop := ev.property
	if prop == C.None {
		prop = ev.target
	}
	old := C.giodeIgnoreXErrors()
	ok := true
	switch ev.target {
	case a.targets:
		longs := []C.long{C.long(a.targets)}
		for _, t := range s.types {
			longs = append(longs, C.long(t))
		}
		C.XChangeProperty(w.x, ev.requestor, prop, C.XA_ATOM, 32, C.PropModeReplace, (*C.uchar)(unsafe.Pointer(&longs[0])), C.int(len(longs)))
	case a.uriList, a.utf8, a.plain, a.plainUTF8:
		data := s.text
		if ev.target == a.uriList {
			data = s.uris
		}
		if data == "" {
			ok = false
			break
		}
		c := C.CString(data)
		C.XChangeProperty(w.x, ev.requestor, prop, ev.target, 8, C.PropModeReplace, (*C.uchar)(unsafe.Pointer(c)), C.int(len(data)))
		C.free(unsafe.Pointer(c))
	default:
		ok = false
	}
	var xev C.XEvent
	n := (*C.XSelectionEvent)(unsafe.Pointer(&xev))
	n._type = C.SelectionNotify
	n.display = w.x
	n.requestor = ev.requestor
	n.selection = ev.selection
	n.target = ev.target
	n.property = prop
	if !ok {
		n.property = C.None
	}
	n.time = ev.time
	C.XSendEvent(w.x, ev.requestor, C.False, C.NoEventMask, &xev)
	C.XSync(w.x, C.False)
	C.XSetErrorHandler(old)
}
`},
	{file: "app/giode_dragsrc_wayland.go", new: `// Added by giode's Gio patches: dragging out of Wayland windows.

//go:build ((linux && !android) || freebsd) && !nowayland

package app

/*
#cgo linux pkg-config: wayland-client
#cgo freebsd LDFLAGS: -lwayland-client
#cgo freebsd CFLAGS: -I/usr/local/include

#include <stdlib.h>
#include <wayland-client.h>

extern const struct wl_data_source_listener gio_data_source_listener;
*/
import "C"

import (
	"syscall"
	"unsafe"

	"gioui.org/io/pointer"
)

type giodeWlSrc struct {
	source     *C.struct_wl_data_source
	req        *giodeDragReq
	uris, text string
	win        *window
}

// giodeDragStart starts a requested drag; it runs after every
// dispatch.
func (w *window) giodeDragStart() {
	giodeDragFrom(w)
	r := giodeTakeDrag()
	if r == nil {
		return
	}
	d := w.disp
	s := d.seat
	if s == nil || d.dataDeviceManager == nil || s.dataDev == nil {
		r.done(false)
		return
	}
	if s.giodeSrc.source != nil {
		s.giodeSrcEnd(false)
	}
	src := C.wl_data_device_manager_create_data_source(d.dataDeviceManager)
	C.wl_data_source_add_listener(src, &C.gio_data_source_listener, unsafe.Pointer(s.seat))
	offer := func(mime string) {
		c := C.CString(mime)
		C.wl_data_source_offer(src, c)
		C.free(unsafe.Pointer(c))
	}
	if len(r.files) > 0 {
		offer("text/uri-list")
	}
	if r.text != "" {
		offer("text/plain;charset=utf-8")
		offer("UTF8_STRING")
		offer("text/plain")
	}
	if C.wl_proxy_get_version((*C.struct_wl_proxy)(unsafe.Pointer(src))) >= 3 {
		C.wl_data_source_set_actions(src, C.WL_DATA_DEVICE_MANAGER_DND_ACTION_COPY)
	}
	s.giodeSrc = giodeWlSrc{source: src, req: r, uris: giodeURIList(r.files), text: r.text, win: w}
	C.wl_data_device_start_drag(s.dataDev, src, w.surf, nil, s.serial)
}

// giodeSrcSend writes the dragged data a target asked for, reporting
// whether source is the drag's.
func (s *wlSeat) giodeSrcSend(source *C.struct_wl_data_source, mime *C.char, fd C.int32_t) bool {
	if source != s.giodeSrc.source || source == nil {
		return false
	}
	data := s.giodeSrc.text
	if C.GoString(mime) == "text/uri-list" {
		data = s.giodeSrc.uris
	}
	go func() {
		defer syscall.Close(int(fd))
		syscall.Write(int(fd), []byte(data))
	}()
	return true
}

// giodeSrcEnd ends the drag: the compositor took the pointer for it,
// and Gio gets the button's release it didn't see.
func (s *wlSeat) giodeSrcEnd(dropped bool) {
	src := s.giodeSrc
	if src.source == nil {
		return
	}
	s.giodeSrc = giodeWlSrc{}
	C.wl_data_source_destroy(src.source)
	if w := src.win; w != nil && w.pointerBtns&pointer.ButtonPrimary != 0 {
		w.pointerBtns &^= pointer.ButtonPrimary
		w.ProcessEvent(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: w.pointerBtns, Position: w.lastPos.Mul(float32(w.scale))})
	}
	if src.req != nil && src.req.done != nil {
		src.req.done(dropped)
	}
}
`},
	{
		file: "app/os_x11.go",
		old: `	giodeXdnd giodeXdnd
`,
		new: `	giodeXdnd giodeXdnd
	// giode: dragging out (XDND source).
	giodeSrc giodeX11Src
`,
	},
	{
		file: "app/os_x11.go",
		old: `		if C.XFilterEvent(xev, C.None) == C.True {
			continue
		}
`,
		new: `		if C.XFilterEvent(xev, C.None) == C.True {
			continue
		}
		if w.giodeDragSource(unsafe.Pointer(xev)) {
			continue
		}
`,
	},
	{
		file: "app/os_x11.go",
		old: `	xfd := C.XConnectionNumber(w.x)
`,
		new: `	w.giodeDragStart()
	xfd := C.XConnectionNumber(w.x)
`,
	},
	{
		file: "app/os_wayland.go",
		old: `	giodeDnd giodeDnd
}
`,
		new: `	giodeDnd giodeDnd
	// giode: the drag out of one of the windows.
	giodeSrc giodeWlSrc
}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `	s := callbackLoad(data).(*wlSeat)
	content := s.content
`,
		new: `	s := callbackLoad(data).(*wlSeat)
	if s.giodeSrcSend(source, mime, fd) {
		return
	}
	content := s.content
`,
	},
	{
		file: "app/os_wayland.go",
		old: `func gio_onDataSourceCancelled(data unsafe.Pointer, source *C.struct_wl_data_source) {
	s := callbackLoad(data).(*wlSeat)
`,
		new: `func gio_onDataSourceCancelled(data unsafe.Pointer, source *C.struct_wl_data_source) {
	s := callbackLoad(data).(*wlSeat)
	if source == s.giodeSrc.source {
		s.giodeSrcEnd(false)
		return
	}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `func gio_onDataSourceDNDFinished(data unsafe.Pointer, source *C.struct_wl_data_source) {
}
`,
		new: `func gio_onDataSourceDNDFinished(data unsafe.Pointer, source *C.struct_wl_data_source) {
	if s := callbackLoad(data).(*wlSeat); source == s.giodeSrc.source {
		s.giodeSrcEnd(true)
	}
}
`,
	},
	{
		file: "app/os_wayland.go",
		old: `	select {
	case e := <-w.clipReads:
`,
		new: `	w.giodeDragStart()
	select {
	case e := <-w.clipReads:
`,
	},
}

// TagDragSource is the build tag of builds against patches with
// GiodeStartDrag (revision 19 on), for giode versions that use it;
// builds have the earlier tags too.
const TagDragSource = "giode_gio5"

// a11yAndroid lets giode's accessibility tree drive TalkBack: GioView
// fills its virtual nodes from GiodeSetA11yProvider's JSON (class, text,
// hint, state, checked, selected, heading, pane title, range, list
// position, error, live region, actions), runs their actions through it
// (click, scroll, set text, expand, collapse), finds the node under a
// finger exploring the screen, and announces what it asks. Without a
// provider, Gio's own semantic tree is used as before.
var a11yAndroid = []patch{
	{file: "app/giode_a11y.go", new: `// Added by giode's Gio patches: a screen reader's tree from giode.

package app

// GiodeA11yProvider gives a screen reader the UI as giode describes it,
// in place of Gio's own semantic tree. Node IDs are positive; 0 is the
// root. It's called on the platform's UI thread.
type GiodeA11yProvider interface {
	// A11yActive reports, every frame, whether a screen reader is on.
	A11yActive(on bool)
	// A11yNode describes node id as JSON for the platform's bridge.
	A11yNode(id int) string
	// A11yAt returns the node to explore at x, y (window pixels), 0 for
	// none.
	A11yAt(x, y float32) int
	// A11yAction performs a platform action on node id.
	A11yAction(id, action int, arg string) bool
	// A11yChanged returns the nodes changed since the last frame (-1 the
	// root) and text to announce.
	A11yChanged() (ids []int, announce []string, assertive []bool)
}

var giodeA11y GiodeA11yProvider

// GiodeSetA11yProvider sets the provider; call it before creating
// windows.
func GiodeSetA11yProvider(p GiodeA11yProvider) {
	giodeA11y = p
}
`},
	{
		file: "app/os_android.go",
		old:  "func (w *window) SetInputHint(mode key.InputHint) {\n",
		new: `//export Java_org_gioui_GioView_giodeA11yOn
func Java_org_gioui_GioView_giodeA11yOn(env *C.JNIEnv, class C.jclass) C.jboolean {
	if giodeA11y != nil {
		return C.JNI_TRUE
	}
	return C.JNI_FALSE
}

//export Java_org_gioui_GioView_giodeA11yNode
func Java_org_gioui_GioView_giodeA11yNode(env *C.JNIEnv, class C.jclass, id C.jint) C.jstring {
	if giodeA11y == nil {
		return 0
	}
	return javaString(env, giodeA11y.A11yNode(int(id)))
}

//export Java_org_gioui_GioView_giodeA11yAt
func Java_org_gioui_GioView_giodeA11yAt(env *C.JNIEnv, class C.jclass, x, y C.jfloat) C.jint {
	if giodeA11y == nil {
		return 0
	}
	return C.jint(giodeA11y.A11yAt(float32(x), float32(y)))
}

//export Java_org_gioui_GioView_giodeA11yAction
func Java_org_gioui_GioView_giodeA11yAction(env *C.JNIEnv, class C.jclass, id, action C.jint, arg C.jstring) C.jboolean {
	if giodeA11y == nil {
		return C.JNI_FALSE
	}
	s := ""
	if arg != 0 {
		s = goString(env, arg)
	}
	if giodeA11y.A11yAction(int(id), int(action), s) {
		return C.JNI_TRUE
	}
	return C.JNI_FALSE
}

// giodeAnnounce is GioView.giodeAnnounce, looked up on first use.
var giodeAnnounce, giodeSelection C.jmethodID

// giodeA11yFrame tells giode's provider whether a screen reader is on,
// and the screen reader what changed (giode).
func (w *window) giodeA11yFrame(env *C.JNIEnv, active bool) {
	giodeA11y.A11yActive(active)
	if !active {
		return
	}
	ids, texts, assertive := giodeA11y.A11yChanged()
	for _, id := range ids {
		callVoidMethod(env, w.view, gioView.sendA11yChange, jvalue(C.jint(id)))
	}
	if sel, ok := giodeA11y.(interface {
		A11ySelection() (id, start, end, count int, ok bool)
	}); ok {
		if id, start, end, count, moved := sel.A11ySelection(); moved {
			if giodeSelection == nil {
				giodeSelection = getMethodID(env, getObjectClass(env, w.view), "giodeSelection", "(IIII)V")
			}
			callVoidMethod(env, w.view, giodeSelection, jvalue(C.jint(id)), jvalue(C.jint(start)), jvalue(C.jint(end)), jvalue(C.jint(count)))
		}
	}
	if len(texts) == 0 {
		return
	}
	if giodeAnnounce == nil {
		giodeAnnounce = getMethodID(env, getObjectClass(env, w.view), "giodeAnnounce", "(Ljava/lang/String;Z)V")
	}
	for i, t := range texts {
		callVoidMethod(env, w.view, giodeAnnounce, jvalue(javaString(env, t)), jvalue(javaBool(assertive[i])))
	}
}

func (w *window) SetInputHint(mode key.InputHint) {
`,
	},
	{
		file: "app/os_android.go",
		old: `	if a11yActive {
		if newR, oldR := w.callbacks.SemanticRoot(), w.semantic.rootID; newR != oldR {
`,
		new: `	if giodeA11y != nil {
		w.giodeA11yFrame(env, a11yActive)
	} else if a11yActive {
		if newR, oldR := w.callbacks.SemanticRoot(), w.semantic.rootID; newR != oldR {
`,
	},
	{
		file: "app/GioView.java",
		old:  "\tstatic private native long onCreateView(GioView view);\n",
		new: "\tstatic private native long onCreateView(GioView view);\n" +
			"\tstatic private native boolean giodeA11yOn();\n" +
			"\tstatic private native String giodeA11yNode(int id);\n" +
			"\tstatic private native int giodeA11yAt(float x, float y);\n" +
			"\tstatic private native boolean giodeA11yAction(int id, int action, String arg);\n",
	},
	{
		file: "app/GioView.java",
		old: "\t\t\t\tGioView.this.getLocationOnScreen(screenOff);\n" +
			"\t\t\t\tinfo = GioView.this.initializeAccessibilityNodeInfo(nhandle, viewId, screenOff[0], screenOff[1], info);\n",
		new: "\t\t\t\tGioView.this.getLocationOnScreen(screenOff);\n" +
			"\t\t\t\tif (giodeA11yOn()) {\n" +
			"\t\t\t\t\tGioView.this.giodeFill(info, viewId, screenOff);\n" +
			"\t\t\t\t\treturn info;\n" +
			"\t\t\t\t}\n" +
			"\t\t\t\tinfo = GioView.this.initializeAccessibilityNodeInfo(nhandle, viewId, screenOff[0], screenOff[1], info);\n",
	},
	{
		file: "app/GioView.java",
		old: "\t\t\t\tif (viewId == View.NO_ID) {\n" +
			"\t\t\t\t\treturn GioView.this.performAccessibilityAction(action, arguments);\n" +
			"\t\t\t\t}\n",
		new: "\t\t\t\tif (viewId == View.NO_ID) {\n" +
			"\t\t\t\t\treturn GioView.this.performAccessibilityAction(action, arguments);\n" +
			"\t\t\t\t}\n" +
			"\t\t\t\tif (giodeA11yOn()) {\n" +
			"\t\t\t\t\treturn GioView.this.giodePerform(viewId, action, arguments);\n" +
			"\t\t\t\t}\n",
	},
	{
		file: "app/GioView.java",
		old: "\t\tif (!accessManager.isTouchExplorationEnabled()) {\n" +
			"\t\t\treturn super.dispatchHoverEvent(event);\n" +
			"\t\t}\n",
		new: "\t\tif (!accessManager.isTouchExplorationEnabled()) {\n" +
			"\t\t\treturn super.dispatchHoverEvent(event);\n" +
			"\t\t}\n" +
			"\t\tif (giodeA11yOn()) {\n" +
			"\t\t\tgiodeHover(event);\n" +
			"\t\t\treturn true;\n" +
			"\t\t}\n",
	},
	{
		file: "app/GioView.java",
		old:  "\tvoid sendA11yEvent(int eventType, int viewId) {\n",
		new: `	// giode: accessibility nodes from giode's tree (GiodeSetA11yProvider).
	private int giodeFocusId = View.NO_ID;
	private int giodeHoverId = View.NO_ID;

	private void giodeFill(AccessibilityNodeInfo info, int viewId, int[] screenOff) {
		String json = giodeA11yNode(viewId == View.NO_ID ? 0 : viewId);
		if (json == null || json.isEmpty()) {
			return;
		}
		try {
			org.json.JSONObject o = new org.json.JSONObject(json);
			org.json.JSONArray ch = o.optJSONArray("children");
			if (ch != null) {
				for (int i = 0; i < ch.length(); i++) {
					info.addChild(this, ch.getInt(i));
				}
			}
			if (viewId == View.NO_ID) {
				return;
			}
			int parent = o.optInt("parent", 0);
			if (parent > 0) {
				info.setParent(this, parent);
			} else {
				info.setParent(this);
			}
			info.setBoundsInScreen(new Rect(o.optInt("l") + screenOff[0], o.optInt("t") + screenOff[1], o.optInt("r") + screenOff[0], o.optInt("b") + screenOff[1]));
			info.setClassName(o.optString("cls", "android.view.View"));
			String text = o.optString("text", "");
			if (!text.isEmpty()) {
				info.setText(text);
			}
			String hint = o.optString("hint", "");
			if (!hint.isEmpty() && Build.VERSION.SDK_INT >= 26) {
				info.setHintText(hint);
			}
			String state = o.optString("state", "");
			if (!state.isEmpty() && Build.VERSION.SDK_INT >= 30) {
				info.setStateDescription(state);
			}
			String err = o.optString("error", "");
			if (!err.isEmpty()) {
				info.setContentInvalid(true);
				info.setError(err);
			}
			String pane = o.optString("pane", "");
			if (!pane.isEmpty() && Build.VERSION.SDK_INT >= 28) {
				info.setPaneTitle(pane);
			}
			info.setCheckable(o.optBoolean("checkable"));
			info.setChecked(o.optBoolean("checked"));
			info.setSelected(o.optBoolean("selected"));
			info.setEnabled(!o.optBoolean("disabled"));
			info.setFocusable(o.optBoolean("focusable"));
			info.setFocused(o.optBoolean("focused"));
			info.setClickable(o.optBoolean("clickable"));
			info.setScrollable(o.optBoolean("scrollable"));
			info.setEditable(o.optBoolean("editable"));
			info.setPassword(o.optBoolean("password"));
			if (Build.VERSION.SDK_INT >= 24) {
				info.setImportantForAccessibility(o.optBoolean("important"));
			}
			if (Build.VERSION.SDK_INT >= 28) {
				info.setHeading(o.optBoolean("heading"));
			}
			info.setLiveRegion(o.optInt("live", 0));
			if (o.optBoolean("range")) {
				info.setRangeInfo(AccessibilityNodeInfo.RangeInfo.obtain(AccessibilityNodeInfo.RangeInfo.RANGE_TYPE_FLOAT,
					(float) o.optDouble("min", 0), (float) o.optDouble("max", 1), (float) o.optDouble("now", 0)));
			}
			if (o.optBoolean("item")) {
				info.setCollectionItemInfo(AccessibilityNodeInfo.CollectionItemInfo.obtain(o.optInt("row"), 1, 0, 1, o.optBoolean("heading"), o.optBoolean("selected")));
			}
			if (o.has("selStart") && o.has("selEnd")) {
				info.setTextSelection(o.optInt("selStart"), o.optInt("selEnd"));
			}
			org.json.JSONArray acts = o.optJSONArray("actions");
			if (acts != null) {
				for (int i = 0; i < acts.length(); i++) {
					info.addAction(acts.getInt(i));
				}
			}
			boolean focused = viewId == giodeFocusId;
			info.setAccessibilityFocused(focused);
			info.addAction(focused ? AccessibilityNodeInfo.ACTION_CLEAR_ACCESSIBILITY_FOCUS : AccessibilityNodeInfo.ACTION_ACCESSIBILITY_FOCUS);
			info.setVisibleToUser(true);
		} catch (org.json.JSONException e) {
		}
	}

	private boolean giodePerform(int viewId, int action, Bundle arguments) {
		switch (action) {
		case AccessibilityNodeInfo.ACTION_ACCESSIBILITY_FOCUS:
			if (giodeFocusId != viewId) {
				giodeFocusId = viewId;
				invalidate();
				sendA11yEvent(AccessibilityEvent.TYPE_VIEW_ACCESSIBILITY_FOCUSED, viewId);
			}
			return true;
		case AccessibilityNodeInfo.ACTION_CLEAR_ACCESSIBILITY_FOCUS:
			if (giodeFocusId == viewId) {
				giodeFocusId = View.NO_ID;
				invalidate();
				sendA11yEvent(AccessibilityEvent.TYPE_VIEW_ACCESSIBILITY_FOCUS_CLEARED, viewId);
			}
			return true;
		}
		String arg = null;
		if (arguments != null) {
			CharSequence cs = arguments.getCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE);
			if (cs != null) {
				arg = cs.toString();
			}
			if (action == AccessibilityNodeInfo.ACTION_SET_SELECTION) {
				int start = arguments.getInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, -1);
				int end = arguments.getInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, -1);
				if (start < 0 || end < 0) {
					return false;
				}
				arg = start + "," + end;
			}
		}
		boolean ok = giodeA11yAction(viewId, action, arg);
		if (ok && action == AccessibilityNodeInfo.ACTION_CLICK) {
			sendA11yEvent(AccessibilityEvent.TYPE_VIEW_CLICKED, viewId);
		}
		return ok;
	}

	private void giodeHover(MotionEvent event) {
		int id = View.NO_ID;
		if (event.getAction() != MotionEvent.ACTION_HOVER_EXIT) {
			id = giodeA11yAt(event.getX(), event.getY());
			if (id <= 0) {
				id = View.NO_ID;
			}
		}
		if (id == giodeHoverId) {
			return;
		}
		if (id != View.NO_ID) {
			sendA11yEvent(AccessibilityEvent.TYPE_VIEW_HOVER_ENTER, id);
		}
		if (giodeHoverId != View.NO_ID) {
			sendA11yEvent(AccessibilityEvent.TYPE_VIEW_HOVER_EXIT, giodeHoverId);
		}
		giodeHoverId = id;
	}

	// giodeSelection tells TalkBack a text field's caret or selection
	// moved: from is the anchor, to the caret, in UTF-16 units.
	void giodeSelection(int viewId, int from, int to, int count) {
		if (!accessManager.isEnabled()) {
			return;
		}
		AccessibilityEvent event = obtainA11yEvent(AccessibilityEvent.TYPE_VIEW_TEXT_SELECTION_CHANGED, viewId);
		event.setFromIndex(from);
		event.setToIndex(to);
		event.setItemCount(count);
		getParent().requestSendAccessibilityEvent(this, event);
	}

	void giodeAnnounce(String text, boolean assertive) {
		if (accessManager.isEnabled()) {
			announceForAccessibility(text);
		}
	}

	void sendA11yEvent(int eventType, int viewId) {
`,
	},
}

// TagA11y is the build tag of builds against patches with
// GiodeSetA11yProvider (revision 20 on), for giode versions that use it;
// builds have the earlier tags too.
const TagA11y = "giode_gio6"

// TagAutofill is the build tag of builds against patches with
// app.GiodeSetAutofill (revision 22 on).
const TagAutofill = "giode_gio7"

// All is every patch, for builds of any target: the Android ones only
// touch Android's files. Builds against it have the giode_gio tag (see
// Tag).
var All = append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append(append([]patch{}, Android...), underlay...), windowsMinimized...), windowsFullscreen...), macosFullscreen...), fileDrag...), inject...), windowsBackground...), iosSimulatorShaders...), iosResize...), androidReattach...), iosKeyboard...), returnKey...), iosKeyboardInset...), iosTextInput...), inputPlain...), dragSource...), a11yAndroid...), autofill...), linuxWindow...), pinch...), windowsFrame...), clearColor...)

// windowsBackground fills a new Windows window with the app's background
// color until its first frame: Gio skips the window's background erase,
// so Windows showed the window white until then.
var windowsBackground = []patch{
	{
		file: "app/giode_background.go",
		new: `// Added by giode's Gio patches: a new window's color before its first
// frame.

package app

import "sync/atomic"

// giodeBackground is the color as a Windows COLORREF (0x00BBGGRR) with
// bit 24 set, or 0 for none.
var giodeBackground atomic.Uint32

// GiodeSetBackground sets the color windows show until their first frame
// is drawn, where Windows would show white; on false stops it, once the
// first frame is on screen, so later frames don't flicker through it.
func GiodeSetBackground(r, g, b uint8, on bool) {
	if !on {
		giodeBackground.Store(0)
		return
	}
	giodeBackground.Store(1<<24 | uint32(b)<<16 | uint32(g)<<8 | uint32(r))
}
`,
	},
	{
		file: "app/giode_background_windows.go",
		new: `// Added by giode's Gio patches: a new window's color before its first
// frame.

package app

import (
	"syscall"
	"unsafe"

	gowindows "golang.org/x/sys/windows"
)

var (
	giodeDwmapi                = gowindows.NewLazySystemDLL("dwmapi.dll")
	giodeDwmSetWindowAttribute = giodeDwmapi.NewProc("DwmSetWindowAttribute")
	giodeUser32                = syscall.NewLazyDLL("user32.dll")
	giodeGDI32            = syscall.NewLazyDLL("gdi32.dll")
	giodeGetClientRect    = giodeUser32.NewProc("GetClientRect")
	giodeFillRect         = giodeUser32.NewProc("FillRect")
	giodeCreateSolidBrush = giodeGDI32.NewProc("CreateSolidBrush")
	giodeDeleteObject     = giodeGDI32.NewProc("DeleteObject")
)

// giodeEraseBackground fills the window's client area through hdc with
// GiodeSetBackground's color, when one is set.
func giodeEraseBackground(hwnd, hdc uintptr) {
	c := giodeBackground.Load()
	if c == 0 || hdc == 0 {
		return
	}
	var r [4]int32
	giodeGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	brush, _, _ := giodeCreateSolidBrush.Call(uintptr(c & 0xffffff))
	if brush == 0 {
		return
	}
	giodeFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
	giodeDeleteObject.Call(brush)
}

// giodeDarkFrame gives a window without Windows' decorations a dark
// system frame when GiodeSetBackground's color is dark, so what shows of
// the frame before the first frame isn't white.
func giodeDarkFrame(hwnd uintptr) {
	c := giodeBackground.Load()
	if c == 0 {
		return
	}
	r, g, b := c&0xff, c>>8&0xff, c>>16&0xff
	var dark int32
	if 299*r+587*g+114*b < 128*1000 {
		dark = 1
	}
	const dwmwaUseImmersiveDarkMode = 20 // Windows 10 20H1 on; fails harmlessly before.
	giodeDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
}
`,
	},
	{
		file: "app/os_windows.go",
		old: `			// Enable drop shadows when we draw decorations.
			windows.DwmExtendFrameIntoClientArea(w.hwnd, windows.Margins{-1, -1, -1, -1})`,
		new: `			// Enable drop shadows when we draw decorations.
			// giode: by one pixel, rather than -1, the whole window:
			// that made the whole window Windows' frame, white with
			// caption buttons, over which the background erase's GDI
			// fill (alpha 0) doesn't show until the first frame. One
			// pixel keeps the shadow and rounded corners.
			windows.DwmExtendFrameIntoClientArea(w.hwnd, windows.Margins{1, 1, 1, 1})
			giodeDarkFrame(uintptr(w.hwnd))`,
	},
	{
		file: "app/os_windows.go",
		old: `	case windows.WM_ERASEBKGND:
		// Avoid flickering between GPU content and background color.
		return windows.TRUE`,
		new: `	case windows.WM_ERASEBKGND:
		// giode: until the first frame, the app's background color
		// rather than white.
		giodeEraseBackground(uintptr(hwnd), wParam)
		// Avoid flickering between GPU content and background color.
		return windows.TRUE`,
	},
}

// iosResize fixes iOS windows. Reading an empty clipboard doesn't crash.
// The picture keeps its size when the view changes size (the keyboard
// showing or hiding, rotation): the new frame and the Metal drawable's
// size are set outside UIKit's animation, the view draws at once and
// again once the layout settled, and the layer never stretches a frame
// of another size (it showed tall, narrow text after the keyboard
// closed) but places it at the top left.
var iosResize = []patch{
	{
		// An empty pasteboard's string is nil, and CFRelease(NULL)
		// crashed the app reading it; macOS already checks.
		file: "app/os_ios.go",
		old: `	cstr := C.readClipboard()
	defer C.CFRelease(cstr)`,
		new: `	cstr := C.readClipboard()
	if cstr != 0 {
		defer C.CFRelease(cstr)
	}`,
	},
	{
		file: "app/os_ios.m",
		old:  "@import UIKit;\n",
		new:  "@import UIKit;\n@import QuartzCore;\n",
	},
	{
		file: "app/os_ios.m",
		old: `	CGRect frame = self.view.bounds;
	// Adjust view bounds to make room for the keyboard.
	frame.size.height -= _keyboardHeight;
	view.frame = frame;
	gio_onDraw(view.handle);`,
		new: `	CGRect frame = self.view.bounds;
	// Adjust view bounds to make room for the keyboard.
	frame.size.height -= _keyboardHeight;
	// giode: the new size at once, not animated with the keyboard, and
	// the drawable sized to it, so no frame is drawn at the old size.
	[CATransaction begin];
	[CATransaction setDisableActions:YES];
	view.frame = frame;
	if ([view.layer isKindOfClass:[CAMetalLayer class]]) {
		CGFloat s = view.contentScaleFactor;
		((CAMetalLayer *)view.layer).drawableSize = CGSizeMake(frame.size.width * s, frame.size.height * s);
	}
	[CATransaction commit];
	gio_onDraw(view.handle);
	// And again once the layout has settled.
	uintptr_t handle = view.handle;
	dispatch_async(dispatch_get_main_queue(), ^{
		if (view.window != nil && view.handle == handle) {
			gio_onDraw(handle);
		}
	});`,
	},
	{
		file: "app/metal_ios.go",
		old: `		l.needsDisplayOnBoundsChange = YES;
		l.presentsWithTransaction = YES;`,
		new: `		l.needsDisplayOnBoundsChange = YES;
		l.presentsWithTransaction = YES;
		// giode: a frame of another size than the view is placed, not
		// stretched.
		l.contentsGravity = kCAGravityTopLeft;`,
	},
}

// androidReattach lets an Android app come back after its activity was
// destroyed while the process lives on (a foreground service, say):
// Gio hands the new activity's view to the existing window, but first
// waited on a channel only a new window's creation reads, so the new
// activity stayed on its splash screen.
var androidReattach = []patch{
	{
		file: "app/os_android.go",
		old: `	mainWindow.windows <- struct{}{}
	if w.view != 0 {`,
		new: `	if !ok {
		// giode: only a new window's newWindow waits for this; an
		// existing one getting a new view has no one to receive it.
		mainWindow.windows <- struct{}{}
	}
	if w.view != 0 {`,
	},
}

// iosKeyboard asks UIKit for the keyboard only when the view isn't
// already its first responder (and gives it up only when it is), so
// repeated requests while typing leave the keyboard alone.
var iosKeyboard = []patch{
	{
		file: "app/os_ios.go",
		old:  "\t[view becomeFirstResponder];\n",
		new:  "\tif (!view.isFirstResponder) {\n\t\t[view becomeFirstResponder];\n\t}\n\tgiodeKeyboardView = view;\n",
	},
	{
		file: "app/os_ios.go",
		old:  "\t[view resignFirstResponder];\n",
		new:  "\tif (view.isFirstResponder) {\n\t\t[view resignFirstResponder];\n\t}\n",
	},
	{
		file: "app/os_ios.go",
		old:  "static void showTextInput(CFTypeRef viewRef) {\n",
		new: `// giodeKeyboardView is the view the keyboard was last shown for
// (giode), reloaded when the return key changes.
static __weak UIView *giodeKeyboardView;

static void giodeReloadKeyboard(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		UIView *v = giodeKeyboardView;
		if (v != nil && v.isFirstResponder) {
			[v reloadInputViews];
		}
	});
}

static void showTextInput(CFTypeRef viewRef) {
`,
	},
}

// returnKey lets giode make the keyboard's return key read Done for
// single-line fields: app.GiodeSetReturnKeyDone, behind TagReturnKey.
// The key still arrives as Enter.
var returnKey = []patch{
	{
		file: "app/giode_returnkey.go",
		new: `// Added by giode's Gio patches: the software keyboard's return key.

package app

import "sync/atomic"

var giodeReturnDone atomic.Bool

// GiodeSetReturnKeyDone makes the software keyboard's return key read
// Done (on false, the default), on Android and iOS.
func GiodeSetReturnKeyDone(done bool) {
	if giodeReturnDone.Swap(done) != done {
		giodeReturnKeyChanged()
	}
}
`,
	},
	{
		file: "app/giode_returnkey_other.go",
		new: `// Added by giode's Gio patches.

//go:build !android && !ios

package app

func giodeReturnKeyChanged() {}
`,
	},
	{
		file: "app/os_ios.go",
		old:  "func (w *window) SetInputHint(_ key.InputHint) {}\n",
		new: `func (w *window) SetInputHint(_ key.InputHint) {}

// giodeReturnKeyChanged has the keyboard read the return key again
// (giode).
func giodeReturnKeyChanged() {
	C.giodeReloadKeyboard()
}

//export giodeReturnKeyDone
func giodeReturnKeyDone() C.int {
	if giodeReturnDone.Load() {
		return 1
	}
	return 0
}
`,
	},
	{
		file: "app/os_ios.m",
		old:  "- (BOOL)canBecomeFirstResponder {",
		new: `// giode: the return key reads Done for single-line fields.
- (UIReturnKeyType)returnKeyType {
	return giodeReturnKeyDone() ? UIReturnKeyDone : UIReturnKeyDefault;
}

- (BOOL)canBecomeFirstResponder {`,
	},
	{
		file: "app/os_android.go",
		old:  "func (w *window) SetInputHint(mode key.InputHint) {\n",
		new: `// giodeReturnKeyChanged restarts the keyboards' input connections, so
// they read the return key's action again (giode).
func giodeReturnKeyChanged() {
	runOnMain(func(env *C.JNIEnv) {
		for _, w := range windows {
			if w.view != 0 {
				callVoidMethod(env, w.view, gioView.restartInput)
			}
		}
	})
}

//export Java_org_gioui_GioView_giodeReturnDone
func Java_org_gioui_GioView_giodeReturnDone(env *C.JNIEnv, class C.jclass) C.jboolean {
	if giodeReturnDone.Load() {
		return C.JNI_TRUE
	}
	return C.JNI_FALSE
}

func (w *window) SetInputHint(mode key.InputHint) {
`,
	},
	{
		file: "app/GioView.java",
		old:  "\tstatic private native long onCreateView(GioView view);\n",
		new:  "\tstatic private native long onCreateView(GioView view);\n\tstatic private native boolean giodeReturnDone();\n",
	},
	{
		file: "app/GioView.java",
		old:  "\t\teditor.imeOptions = EditorInfo.IME_FLAG_NO_FULLSCREEN | EditorInfo.IME_FLAG_NO_EXTRACT_UI;\n",
		new:  "\t\teditor.imeOptions = EditorInfo.IME_FLAG_NO_FULLSCREEN | EditorInfo.IME_FLAG_NO_EXTRACT_UI;\n\t\tif (giodeReturnDone()) {\n\t\t\t// giode: Done on single-line fields; it arrives as Enter.\n\t\t\teditor.imeOptions |= EditorInfo.IME_ACTION_DONE;\n\t\t}\n",
	},
}

// iosKeyboardInset keeps an iOS view at its full height while the
// keyboard shows, reporting the keyboard as a bottom inset instead (as
// Android's window insets do), so the drawable never changes size when
// the keyboard opens or closes: resizing it showed the last picture,
// drawn at the shorter size, above an empty strip for a frame. Apps
// laid out inside the insets (app.NewContext) stay above the keyboard;
// edge-to-edge ones pad with the bottom inset. It also logs each
// deleteBackward and insertText with GIODE_KEY_LOG set, to see on a
// device whether UIKit repeats a held delete.
var iosKeyboardInset = []patch{
	{
		file: "app/os_ios.m",
		old: `	// Adjust view bounds to make room for the keyboard.
	frame.size.height -= _keyboardHeight;
`,
		new: `	// giode: the view keeps its full height; the keyboard is a bottom
	// inset (viewDrawParams), so the drawable doesn't change size when
	// the keyboard comes or goes.
`,
	},
	{
		file: "app/os_ios.go",
		old:  "\tparams.bottom = insets.bottom*scale;\n",
		new:  "\t// giode: the keyboard covers the bottom of the full-height view.\n\tparams.bottom = MAX(insets.bottom, _keyboardHeight)*scale;\n",
	},
	{
		file: "app/os_ios.go",
		old:  "static struct drawParams viewDrawParams(CFTypeRef viewRef) {\n",
		new:  "// The keyboard's height, in points (os_ios.m).\nextern CGFloat _keyboardHeight;\n\nstatic struct drawParams viewDrawParams(CFTypeRef viewRef) {\n",
	},
	{
		file: "app/os_ios.m",
		old: `- (void)deleteBackward {
	onDeleteBackward(self.handle);
}`,
		new: `- (void)deleteBackward {
	if (giodeKeyLog()) {
		NSLog(@"giode: deleteBackward at %.3f", CACurrentMediaTime());
	}
	onDeleteBackward(self.handle);
}`,
	},
	{
		file: "app/os_ios.m",
		old: `- (void)insertText:(NSString *)text {
	onText(self.handle, (__bridge CFTypeRef)text);
}`,
		new: `- (void)insertText:(NSString *)text {
	if (giodeKeyLog()) {
		NSLog(@"giode: insertText %lu characters at %.3f", (unsigned long)text.length, CACurrentMediaTime());
	}
	onText(self.handle, (__bridge CFTypeRef)text);
}`,
	},
	{
		file: "app/os_ios.m",
		old:  "CGFloat _keyboardHeight;\n",
		new: `CGFloat _keyboardHeight;

// giodeKeyLog reports whether GIODE_KEY_LOG is set: deleteBackward and
// insertText are logged then (giode).
static BOOL giodeKeyLog(void) {
	static int on = -1;
	if (on < 0) {
		const char *v = getenv("GIODE_KEY_LOG");
		on = v != NULL && v[0] != '\0';
	}
	return on;
}
`,
	},
}

// TagReturnKey is the build tag of builds against patches with
// GiodeSetReturnKeyDone (revision 14 on), for giode versions that use
// it; builds have the earlier tags too.
const TagReturnKey = "giode_gio4"

// iosSimulatorShaders makes Gio's shaders pick their simulator Metal
// libraries in simulator builds on any architecture: gioui.org/shader
// takes amd64 for the simulator, and the arm64 simulator of Apple
// silicon Macs got the device's libraries, which Metal refuses ("Target
// OS is incompatible"). Simulator builds have the TagIOSSimulator tag.
var iosSimulatorShaders = append(shaderSimulator("gio"), shaderSimulator("piet")...)

func shaderSimulator(pkg string) []patch {
	return []patch{
		{module: "gioui.org/shader", file: pkg + "/giode_simulator.go", new: `// Added by giode's Gio patches: simulator builds use the simulator's
// Metal libraries, on Apple silicon too.

//go:build giode_iossimulator

package ` + pkg + `

const giodeIOSSimulator = true
`},
		{module: "gioui.org/shader", file: pkg + "/giode_device.go", new: `// Added by giode's Gio patches: simulator builds use the simulator's
// Metal libraries, on Apple silicon too.

//go:build !giode_iossimulator

package ` + pkg + `

const giodeIOSSimulator = false
`},
		{module: "gioui.org/shader", file: pkg + "/shaders.go", all: true,
			old: `if runtime.GOARCH == "amd64" {`,
			new: `if runtime.GOARCH == "amd64" || giodeIOSSimulator {`},
	}
}

// TagIOSSimulator is the build tag of iOS simulator builds, with which
// the patched shaders use the simulator's Metal libraries.
const TagIOSSimulator = "giode_iossimulator"

// Tag is the build tag of builds against patched Gio, which giode uses
// to reach the patches' hooks.
const Tag = "giode_gio"

// Tag2 is the build tag of builds against patches with the underlay's
// release and after-frame hooks, Linux file drags and input injection
// (revision 5 on),
// for giode versions that use them; builds have Tag too.
const Tag2 = "giode_gio2"

// Tag3 is the build tag of builds against patches with
// GiodeSetBackground (revision 9 on), for giode versions that use it;
// builds have Tag and Tag2 too.
const Tag3 = "giode_gio3"

// ErrSkipped is returned, wrapped, when a module can't be patched:
// it replaces or vendors Gio itself, or uses a workspace.
var ErrSkipped = errors.New("not patched")

type module struct {
	Path, Version, Dir string
	Replace            *module
}

// Prepare makes a patched copy of the Gio module the app in dir uses
// and returns the go.mod to build with (go build -modfile), and a
// cleanup function removing it.
func Prepare(dir string, patches []patch) (modfile string, cleanup func(), err error) {
	if _, err := os.Stat(filepath.Join(dir, "vendor")); err == nil {
		return "", nil, fmt.Errorf("%w: the module vendors its dependencies", ErrSkipped)
	}
	if out, err := goCmd(dir, "env", "GOWORK"); err == nil && out != "" && out != "off" {
		return "", nil, fmt.Errorf("%w: the module is in a workspace (%s)", ErrSkipped, out)
	}
	gomodPath, err := goCmd(dir, "env", "GOMOD")
	if err != nil {
		return "", nil, err
	}
	if gomodPath == "" || gomodPath == os.DevNull {
		return "", nil, fmt.Errorf("%w: %s isn't built in module mode", ErrSkipped, dir)
	}
	var replaces []string
	for _, path := range modulePaths(patches) {
		m, err := findModule(dir, path)
		if err != nil {
			if path != gioModule && errors.Is(err, ErrSkipped) {
				continue // the module's own patches only
			}
			return "", nil, err
		}
		patched, err := patchedCopy(m, modulePatches(patches, path))
		if err != nil {
			if path != gioModule && errors.Is(err, ErrSkipped) {
				continue // a version these patches don't fit
			}
			return "", nil, err
		}
		replaces = append(replaces, fmt.Sprintf("replace %s => %s\n", path, quote(patched)))
	}

	tmp, err := os.MkdirTemp("", "giode-mod-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { os.RemoveAll(tmp) }
	// The module root may be above dir, where giode.toml is.
	gomod, err := os.ReadFile(gomodPath)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	gomod = append(gomod, "\n// Added by giode for this build.\n"+strings.Join(replaces, "")...)
	modfile = filepath.Join(tmp, "go.mod")
	if err := os.WriteFile(modfile, gomod, 0o644); err != nil {
		cleanup()
		return "", nil, err
	}
	if sum, err := os.ReadFile(filepath.Join(filepath.Dir(gomodPath), "go.sum")); err == nil {
		if err := os.WriteFile(filepath.Join(tmp, "go.sum"), sum, 0o644); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return modfile, cleanup, nil
}

// patchedCopy returns the directory of a patched copy of m, making it
// the first time.
func patchedCopy(m module, patches []patch) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	name := "gio"
	if m.Path != "" && m.Path != gioModule {
		// gioui.org/shader is gio-shader.
		name = "gio-" + strings.ReplaceAll(strings.TrimPrefix(m.Path, gioModule+"/"), "/", "-")
	}
	dst := filepath.Join(cache, "giode", name, m.Version+"-giode"+revision)
	if _, err := os.Stat(filepath.Join(dst, "go.mod")); err == nil {
		return dst, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), "tmp-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := copyTree(m.Dir, tmp); err != nil {
		return "", err
	}
	if err := apply(tmp, patches); err != nil {
		return "", fmt.Errorf("%s %s: %w", m.Path, m.Version, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		if _, serr := os.Stat(filepath.Join(dst, "go.mod")); serr == nil {
			return dst, nil // another build made it first
		}
		return "", err
	}
	return dst, nil
}

// apply applies patches to the module in dir.
func apply(dir string, patches []patch) error {
	for _, p := range patches {
		file := filepath.Join(dir, filepath.FromSlash(p.file))
		if p.old == "" {
			if _, err := os.Stat(file); err == nil {
				return fmt.Errorf("%w: %s exists already", ErrSkipped, p.file)
			}
			if err := os.WriteFile(file, []byte(p.new), 0o644); err != nil {
				return err
			}
			continue
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		s := string(b)
		n := strings.Count(s, p.old)
		if n == 0 || (n != 1 && !p.all) {
			return fmt.Errorf("%w: %s doesn't have the code the patch expects", ErrSkipped, p.file)
		}
		s = strings.ReplaceAll(s, p.old, p.new)
		if err := os.WriteFile(file, []byte(s), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// copyTree copies the files of src into dst, writable (the module
// cache is read-only).
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}

func quote(path string) string {
	if strings.ContainsAny(path, " \t\"'`") {
		return fmt.Sprintf("%q", path)
	}
	return path
}

func goCmd(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("go %s: %s", strings.Join(args, " "), strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Diff returns giode's patches to the Gio module the app in dir uses
// (not those to other modules, which the platforms Flathub builds for
// don't need),
// as a unified diff with a/ and b/ prefixes (patch -p1 in the module's
// directory), and the module's version. Flathub builds use it: they
// build from upstream sources and patch files, without the giode CLI.
// It needs diff (GNU or BSD).
func Diff(dir string, patches []patch) (diff, version string, err error) {
	m, err := findModule(dir, gioModule)
	if err != nil {
		return "", "", err
	}
	patched, err := patchedCopy(m, modulePatches(patches, gioModule))
	if err != nil {
		return "", "", err
	}
	// diff names files by the paths it's given: run it on a and b.
	tmp, err := os.MkdirTemp("", "giode-diff-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)
	if err := os.Symlink(m.Dir, filepath.Join(tmp, "a")); err != nil {
		return "", "", err
	}
	if err := os.Symlink(patched, filepath.Join(tmp, "b")); err != nil {
		return "", "", err
	}
	cmd := exec.Command("diff", "-ruN", "a", "b")
	cmd.Dir = tmp
	b, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
		return "", "", fmt.Errorf("diff: %w", err)
	}
	return string(b), m.Version, nil
}

// modulePaths lists the modules patches are for, Gio first.
func modulePaths(patches []patch) []string {
	paths := []string{gioModule}
	for _, p := range patches {
		if path := p.modulePath(); !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

// modulePatches are the patches for the module path.
func modulePatches(patches []patch, path string) []patch {
	var ps []patch
	for _, p := range patches {
		if p.modulePath() == path {
			ps = append(ps, p)
		}
	}
	return ps
}

// findModule finds the module path the app in dir uses, downloading it
// when it isn't in the module cache. It returns an error wrapping
// ErrSkipped when go.mod replaces it.
func findModule(dir, path string) (module, error) {
	var m module
	out, err := goCmd(dir, "list", "-m", "-json", path)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		return m, fmt.Errorf("reading go list output: %w", err)
	}
	if m.Replace != nil {
		return m, fmt.Errorf("%w: go.mod replaces %s", ErrSkipped, path)
	}
	if m.Dir == "" {
		if _, err := goCmd(dir, "mod", "download", path); err != nil {
			return m, err
		}
		if out, err = goCmd(dir, "list", "-m", "-json", path); err != nil {
			return m, err
		}
		if err := json.Unmarshal([]byte(out), &m); err != nil || m.Dir == "" {
			return m, fmt.Errorf("can't find the source of %s", path)
		}
	}
	return m, nil
}

// inputPlain gives Gio's keyboard hints giode's plain flag, 0x80: a
// field that wants the text as typed (a terminal, code, names), with no
// corrections, suggestions, capitals or smart punctuation. Android adds
// TYPE_TEXT_FLAG_NO_SUGGESTIONS to the hint's text input type and drops
// auto-correct and sentence capitals; iOS (in iosTextInput) turns off
// capitals and smart punctuation and, as for every field, correction.
// Unpatched Gio takes a flagged hint as plain text: Android's plain
// text class, the web's text input with corrections off.
var inputPlain = []patch{
	{
		file: "app/os_android.go",
		old:  "func (w *window) SetInputHint(mode key.InputHint) {\n\tw.inputHint = mode\n",
		new:  "func (w *window) SetInputHint(mode key.InputHint) {\n\tw.inputHint = mode\n\tplain := mode&0x80 != 0\n\tmode &^= 0x80\n",
	},
	{
		file: "app/os_android.go",
		old:  "\t\tcallVoidMethod(env, w.view, gioView.setInputHint, m)\n",
		new: `		if plain && m&0xf == TYPE_CLASS_TEXT {
			// giode: TYPE_TEXT_FLAG_NO_SUGGESTIONS, no auto-correct or
			// capitals.
			m = m&^(TYPE_TEXT_FLAG_AUTO_CORRECT|TYPE_TEXT_FLAG_CAP_SENTENCES) | 0x80000
		}
		callVoidMethod(env, w.view, gioView.setInputHint, m)
`,
	},
}

// iosTextInput makes Gio's iOS view a UITextInput rather than only a
// UIKeyInput. UIKit repeats a held delete key only for text inputs (a
// UIKeyInput view got one deleteBackward per press), and marked text
// from input methods (Chinese, Japanese, accents) needs it too. The
// keyboard sees the focused editor's text through Gio's editor state,
// in UTF-16 offsets as on macOS, and is told when the app changes the
// text or selection under it, except for a second after a delete, so a
// held delete isn't interrupted (as on Android). Autocorrection and
// spell checking stay off, as they were.
// autofill tells the platforms what a focused field holds, for
// password managers and the keyboard's AutoFill:
// app.GiodeSetAutofill. iOS reads it as the text content type (in
// iosTextInput); Android's view joins the autofill framework for the
// focused field, with its hints, value and autofill.
var autofill = []patch{
	{
		file: "app/giode_autofill.go",
		new: `// Added by giode's Gio patches: what the focused field holds.

package app

import "sync/atomic"

var giodeAutofill atomic.Int32

// GiodeSetAutofill sets what the focused text field holds, for
// password managers and AutoFill: 0 nothing in particular, 1 user name,
// 2 password, 3 new password, 4 email address, 5 one-time code, 6 name,
// 7 phone number, 8 street address, 9 postal code. Call it when the
// focused field changes.
func GiodeSetAutofill(kind int) {
	if giodeAutofill.Swap(int32(kind)) != int32(kind) {
		giodeAutofillChanged()
	}
}
`,
	},
	{
		file: "app/giode_autofill_other.go",
		new: `// Added by giode's Gio patches.

//go:build !android && !ios

package app

func giodeAutofillChanged() {}
`,
	},
	{
		file: "app/os_ios.go",
		old:  "func giodeReturnKeyChanged() {\n\tC.giodeReloadKeyboard()\n}\n",
		new: `func giodeReturnKeyChanged() {
	C.giodeReloadKeyboard()
}

// giodeAutofillChanged has the keyboard read the field's content type
// again (giode).
func giodeAutofillChanged() {
	C.giodeReloadKeyboard()
}

//export giodeAutofillKind
func giodeAutofillKind() C.int {
	return C.int(giodeAutofill.Load())
}
`,
	},
	{
		file: "app/os_android.go",
		old:  "func (w *window) SetInputHint(mode key.InputHint) {\n",
		new: `// giodeAutofillChanged restarts the keyboards' input connections and
// tells the autofill framework the field changed (giode).
func giodeAutofillChanged() {
	runOnMain(func(env *C.JNIEnv) {
		for _, w := range windows {
			if w.view != 0 {
				callVoidMethod(env, w.view, gioView.restartInput)
				m := getMethodID(env, getObjectClass(env, w.view), "giodeAutofillEntered", "()V")
				callVoidMethod(env, w.view, m)
			}
		}
	})
}

//export Java_org_gioui_GioView_giodeAutofillKind
func Java_org_gioui_GioView_giodeAutofillKind(env *C.JNIEnv, class C.jclass) C.jint {
	return C.jint(giodeAutofill.Load())
}

// Java_org_gioui_GioView_giodeAutofill puts a password manager's value
// in the focused field, in place of what it held.
//
//export Java_org_gioui_GioView_giodeAutofill
func Java_org_gioui_GioView_giodeAutofill(env *C.JNIEnv, class C.jclass, handle C.jlong, jtext C.jstring) {
	w := cgo.Handle(handle).Value().(*window)
	st := w.callbacks.EditorState()
	end := max(st.Snippet.Range.End, st.Snippet.Range.Start, st.Selection.Range.Start, st.Selection.Range.End)
	text := goString(env, jtext)
	w.callbacks.EditorReplace(key.Range{Start: 0, End: end}, text)
	n := len([]rune(text))
	w.callbacks.SetEditorSelection(key.Range{Start: n, End: n})
}

func (w *window) SetInputHint(mode key.InputHint) {
`,
	},
	{
		file: "app/GioView.java",
		old:  "\t@Override public InputConnection onCreateInputConnection(EditorInfo editor) {\n",
		new: `	// giode: the focused text field in the autofill framework, for
	// password managers and the keyboard's suggestions.
	static private native int giodeAutofillKind();
	static private native void giodeAutofill(long handle, String text);

	private static String[] giodeAutofillHints(int kind) {
		switch (kind) {
		case 1: return new String[]{View.AUTOFILL_HINT_USERNAME};
		case 2: return new String[]{View.AUTOFILL_HINT_PASSWORD};
		case 3: return new String[]{"newPassword"};
		case 4: return new String[]{View.AUTOFILL_HINT_EMAIL_ADDRESS};
		case 5: return new String[]{"smsOTPCode"};
		case 6: return new String[]{View.AUTOFILL_HINT_NAME};
		case 7: return new String[]{View.AUTOFILL_HINT_PHONE};
		case 8: return new String[]{View.AUTOFILL_HINT_POSTAL_ADDRESS};
		case 9: return new String[]{View.AUTOFILL_HINT_POSTAL_CODE};
		}
		return null;
	}

	void giodeAutofillEntered() {
		if (Build.VERSION.SDK_INT < 26) {
			return;
		}
		android.view.autofill.AutofillManager afm = getContext().getSystemService(android.view.autofill.AutofillManager.class);
		if (afm == null) {
			return;
		}
		if (giodeAutofillKind() != 0) {
			setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_YES);
			afm.notifyViewEntered(this);
		} else {
			afm.notifyViewExited(this);
		}
	}

	@Override public int getAutofillType() {
		return giodeAutofillKind() != 0 ? View.AUTOFILL_TYPE_TEXT : View.AUTOFILL_TYPE_NONE;
	}

	@Override public String[] getAutofillHints() {
		return giodeAutofillHints(giodeAutofillKind());
	}

	@Override public android.view.autofill.AutofillValue getAutofillValue() {
		if (giodeAutofillKind() == 0) {
			return null;
		}
		return android.view.autofill.AutofillValue.forText(getSnippet().snippet);
	}

	@Override public void autofill(android.view.autofill.AutofillValue value) {
		if (value != null && value.isText() && nhandle != 0) {
			giodeAutofill(nhandle, value.getTextValue().toString());
		}
	}

	@Override public void onProvideAutofillStructure(android.view.ViewStructure s, int flags) {
		super.onProvideAutofillStructure(s, flags);
		int kind = giodeAutofillKind();
		if (kind != 0 && Build.VERSION.SDK_INT >= 26) {
			s.setAutofillHints(giodeAutofillHints(kind));
			s.setAutofillType(View.AUTOFILL_TYPE_TEXT);
			s.setAutofillValue(getAutofillValue());
			s.setInputType(this.keyboardHint);
		}
	}

	@Override public InputConnection onCreateInputConnection(EditorInfo editor) {
`,
	},
}

var iosTextInput = []patch{
	{
		file: "app/giode_textinput_ios.go",
		new: `// SPDX-License-Identifier: Unlicense OR MIT

package app

/*
#include <UIKit/UIKit.h>

__attribute__ ((visibility ("hidden"))) void giodeTextInputChanged(CFTypeRef viewRef);
__attribute__ ((visibility ("hidden"))) void giodeSetInputHint(CFTypeRef viewRef, int hint);
*/
import "C"

import (
	"time"
	"unicode/utf8"
	"unsafe"

	"gioui.org/f32"
	"gioui.org/io/key"
)

// giodeSnippetMargin is how many runes of text around the selection the
// keyboard is given (giode).
const giodeSnippetMargin = 256

// giodeDeleteAt is when the keyboard last deleted: the editor applies
// a delete in its next frame, and the change it then reports is the
// keyboard's own, not one to tell the keyboard about.
var giodeDeleteAt time.Time

func giodeNoteDelete() {
	giodeDeleteAt = time.Now()
}

// giodeSetInputHint sets the keyboard's type and traits from hint, with
// giode's plain flag (0x80: no corrections, capitals or smart
// punctuation) on top of Gio's hints.
func (w *window) giodeSetInputHint(h key.InputHint) {
	if w.view != 0 {
		C.giodeSetInputHint(w.view, C.int(h))
	}
}

func (w *window) giodeEditorStateChanged(old, new editorState) {
	if shouldCancelComposition(old, new) {
		if new.compose.Start != -1 {
			w.w.SetComposingRegion(key.Range{Start: -1, End: -1})
		}
		if w.view != 0 && time.Since(giodeDeleteAt) > time.Second {
			C.giodeTextInputChanged(w.view)
		}
	}
	// Keep text around the selection in the snippet the keyboard reads.
	sel := normRange(new.Selection.Range)
	sn := normRange(new.Snippet.Range)
	if sn.Start > max(0, sel.Start-giodeSnippetMargin/2) || sn.End < sel.End {
		w.w.SetEditorSnippet(key.Range{Start: max(0, sel.Start-giodeSnippetMargin), End: sel.End + giodeSnippetMargin})
	}
}

// giodeInsertText inserts text from the keyboard, replacing the marked
// text if there is any.
func giodeInsertText(w *window, text string) {
	st := w.w.EditorState()
	if st.compose.Start == -1 {
		w.w.EditorInsert(text)
		return
	}
	rng := imeRange(st)
	w.w.EditorReplace(rng, text)
	w.w.SetComposingRegion(key.Range{Start: -1, End: -1})
	pos := rng.Start + utf8.RuneCountInString(text)
	w.w.SetEditorSelection(key.Range{Start: pos, End: pos})
}

func giodeRunes(st editorState, start, end C.long) key.Range {
	return normRange(key.Range{Start: st.RunesIndex(int(max(start, 0))), End: st.RunesIndex(int(max(end, 0)))})
}

// giodeTextState fills out with the selection's start and end, the
// marked text's (-1 without), and the end of the known text, in UTF-16
// offsets.
//
//export giodeTextState
func giodeTextState(h C.uintptr_t, out *C.long) {
	st := viewFor(h).w.EditorState()
	v := unsafe.Slice(out, 5)
	sel := normRange(st.Selection.Range)
	v[0] = C.long(st.UTF16Index(sel.Start))
	v[1] = C.long(st.UTF16Index(sel.End))
	v[2], v[3] = -1, -1
	if st.compose.Start != -1 {
		c := normRange(st.compose)
		v[2] = C.long(st.UTF16Index(c.Start))
		v[3] = C.long(st.UTF16Index(c.End))
	}
	v[4] = C.long(st.UTF16Index(max(normRange(st.Snippet.Range).End, sel.End)))
}

// giodeTextIn returns the known text between UTF-16 offsets start and
// end, asking the editor for more when it reaches beyond the snippet.
//
//export giodeTextIn
func giodeTextIn(h C.uintptr_t, start, end C.long) C.CFTypeRef {
	w := viewFor(h)
	st := w.w.EditorState()
	r := giodeRunes(st, start, end)
	sn := normRange(st.Snippet.Range)
	if r.Start < sn.Start || r.End > sn.End {
		sel := normRange(st.Selection.Range)
		w.w.SetEditorSnippet(key.Range{
			Start: max(0, min(r.Start, sel.Start)-giodeSnippetMargin),
			End:   max(r.End, sel.End) + giodeSnippetMargin,
		})
	}
	runes := []rune(st.Snippet.Text)
	a := min(max(r.Start-sn.Start, 0), len(runes))
	b := min(max(r.End-sn.Start, a), len(runes))
	return stringToNSString(string(runes[a:b]))
}

//export giodeReplaceText
func giodeReplaceText(h C.uintptr_t, start, end C.long, text C.CFTypeRef) {
	w := viewFor(h)
	w.w.EditorReplace(giodeRunes(w.w.EditorState(), start, end), nsstringToString(text))
}

//export giodeSetSelection
func giodeSetSelection(h C.uintptr_t, start, end C.long) {
	w := viewFor(h)
	w.w.SetEditorSelection(giodeRunes(w.w.EditorState(), start, end))
}

// giodeSetMarkedText replaces the marked text (or the selection) with
// text, marks it, and selects selStart to selEnd within it (UTF-16
// offsets; -1 puts the caret after it).
//
//export giodeSetMarkedText
func giodeSetMarkedText(h C.uintptr_t, text C.CFTypeRef, selStart, selEnd C.long) {
	w := viewFor(h)
	str := nsstringToString(text)
	rng := imeRange(w.w.EditorState())
	w.w.EditorReplace(rng, str)
	comp := key.Range{Start: rng.Start, End: rng.Start + utf8.RuneCountInString(str)}
	if comp.Start == comp.End {
		w.w.SetComposingRegion(key.Range{Start: -1, End: -1})
	} else {
		w.w.SetComposingRegion(comp)
	}
	sel := key.Range{Start: comp.End, End: comp.End}
	if selStart >= 0 {
		st := w.w.EditorState()
		off := C.long(st.UTF16Index(comp.Start))
		sel = giodeRunes(st, off+selStart, off+selEnd)
		sel.Start = min(max(sel.Start, comp.Start), comp.End)
		sel.End = min(max(sel.End, comp.Start), comp.End)
	}
	w.w.SetEditorSelection(sel)
}

//export giodeUnmarkText
func giodeUnmarkText(h C.uintptr_t) {
	viewFor(h).w.SetComposingRegion(key.Range{Start: -1, End: -1})
}

// giodeCaretRect fills out with the caret's x, y, width and height in
// the view's pixels.
//
//export giodeCaretRect
func giodeCaretRect(h C.uintptr_t, out *C.double) {
	sel := viewFor(h).w.EditorState().Selection
	a := sel.Transform.Transform(sel.Pos.Sub(f32.Pt(0, sel.Ascent)))
	b := sel.Transform.Transform(sel.Pos.Add(f32.Pt(0, sel.Descent)))
	v := unsafe.Slice(out, 4)
	v[0], v[1] = C.double(min(a.X, b.X)), C.double(min(a.Y, b.Y))
	v[2], v[3] = C.double(max(a.X, b.X)-min(a.X, b.X)), C.double(max(a.Y, b.Y)-min(a.Y, b.Y))
}
`,
	},
	{
		file: "app/os_ios.go",
		old:  "func (w *window) EditorStateChanged(old, new editorState) {}\n",
		new:  "func (w *window) EditorStateChanged(old, new editorState) {\n\tw.giodeEditorStateChanged(old, new)\n}\n",
	},
	{
		file: "app/os_ios.go",
		old:  "func (w *window) SetInputHint(_ key.InputHint) {}\n",
		new:  "func (w *window) SetInputHint(h key.InputHint) {\n\tw.giodeSetInputHint(h)\n}\n",
	},
	{
		file: "app/os_ios.go",
		old:  "\tw := viewFor(h)\n\tw.w.EditorInsert(nsstringToString(str))\n",
		new:  "\tgiodeInsertText(viewFor(h), nsstringToString(str))\n",
	},
	{
		file: "app/os_ios.go",
		old:  "\tviewFor(h).onKeyCommand(key.NameDeleteBackward)\n",
		new:  "\tgiodeNoteDelete()\n\tviewFor(h).onKeyCommand(key.NameDeleteBackward)\n",
	},
	{
		file: "app/os_ios.m",
		old:  "@interface GioView: UIView <UIKeyInput>\n@property uintptr_t handle;\n@end\n",
		new: `@interface GioView: UIView <UITextInput>
@property uintptr_t handle;
@end

// giode: UITextInput positions and ranges are UTF-16 offsets into the
// focused editor's text.
@interface GiodeTextPosition : UITextPosition
@property (nonatomic) NSInteger offset;
+ (GiodeTextPosition *)at:(NSInteger)offset;
@end

@implementation GiodeTextPosition
+ (GiodeTextPosition *)at:(NSInteger)offset {
	GiodeTextPosition *p = [[GiodeTextPosition alloc] init];
	p.offset = MAX(offset, 0);
	return p;
}
@end

@interface GiodeTextRange : UITextRange
@property (nonatomic) NSInteger from;
@property (nonatomic) NSInteger to;
+ (GiodeTextRange *)from:(NSInteger)from to:(NSInteger)to;
@end

@implementation GiodeTextRange
+ (GiodeTextRange *)from:(NSInteger)from to:(NSInteger)to {
	GiodeTextRange *r = [[GiodeTextRange alloc] init];
	r.from = MAX(MIN(from, to), 0);
	r.to = MAX(MAX(from, to), 0);
	return r;
}
- (UITextPosition *)start {
	return [GiodeTextPosition at:self.from];
}
- (UITextPosition *)end {
	return [GiodeTextPosition at:self.to];
}
- (BOOL)isEmpty {
	return self.from == self.to;
}
@end

static NSInteger giodeOffset(UITextPosition *p) {
	if ([p isKindOfClass:[GiodeTextPosition class]]) {
		return ((GiodeTextPosition *)p).offset;
	}
	return 0;
}

static BOOL giodeRange(UITextRange *r, NSInteger *from, NSInteger *to) {
	if (![r isKindOfClass:[GiodeTextRange class]]) {
		return NO;
	}
	*from = ((GiodeTextRange *)r).from;
	*to = ((GiodeTextRange *)r).to;
	return YES;
}

static __weak id<UITextInputDelegate> giodeInputDelegate;
// giodeHint is Gio's keyboard hint for the focused editor, with giode's
// plain flag (0x80).
static int giodeHint;
static NSDictionary<NSAttributedStringKey, id> *giodeMarkedTextStyle;
static UITextInputStringTokenizer *giodeTokenizer;
static __weak UIView *giodeTokenizerView;

// giodeSetInputHint keeps hint for the keyboard traits and, when it
// changed while the keyboard shows, has the keyboard read them again.
void giodeSetInputHint(CFTypeRef viewRef, int hint) {
	if (hint == giodeHint) {
		return;
	}
	giodeHint = hint;
	UIView *view = (__bridge UIView *)viewRef;
	if (view.isFirstResponder) {
		[view reloadInputViews];
	}
}

// giodeTextInputChanged tells the keyboard that the text or selection
// changed under it.
void giodeTextInputChanged(CFTypeRef viewRef) {
	UIView<UITextInput> *view = (__bridge UIView<UITextInput> *)viewRef;
	id<UITextInputDelegate> d = giodeInputDelegate;
	if (d == nil || !view.isFirstResponder) {
		return;
	}
	[d selectionWillChange:view];
	[d textWillChange:view];
	[d textDidChange:view];
	[d selectionDidChange:view];
}
`,
	},
	{
		file: "app/os_ios.m",
		old:  "- (void)onUpArrow {",
		new: `// giode: UITextInput.

- (id<UITextInputDelegate>)inputDelegate {
	return giodeInputDelegate;
}

- (void)setInputDelegate:(id<UITextInputDelegate>)d {
	giodeInputDelegate = d;
}

- (NSDictionary<NSAttributedStringKey, id> *)markedTextStyle {
	return giodeMarkedTextStyle;
}

- (void)setMarkedTextStyle:(NSDictionary<NSAttributedStringKey, id> *)style {
	giodeMarkedTextStyle = [style copy];
}

- (id<UITextInputTokenizer>)tokenizer {
	if (giodeTokenizer == nil || giodeTokenizerView != self) {
		giodeTokenizer = [[UITextInputStringTokenizer alloc] initWithTextInput:self];
		giodeTokenizerView = self;
	}
	return giodeTokenizer;
}

// giode: text fields get the keyboard's corrections and predictions;
// numbers, addresses, passwords and plain fields don't.
- (UITextAutocorrectionType)autocorrectionType {
	return (giodeHint & 0x80) || (giodeHint & 0x7f) >= 2 || giodeAutofillKind() != 0 ? UITextAutocorrectionTypeNo : UITextAutocorrectionTypeDefault;
}

- (UITextSpellCheckingType)spellCheckingType {
	return (giodeHint & 0x80) || (giodeHint & 0x7f) >= 2 || giodeAutofillKind() != 0 ? UITextSpellCheckingTypeNo : UITextSpellCheckingTypeDefault;
}

// giode: what the field holds, for the keyboard's AutoFill of
// passwords, one-time codes and contact details.
- (UITextContentType)textContentType {
	switch (giodeAutofillKind()) {
	case 1: return UITextContentTypeUsername;
	case 2: return UITextContentTypePassword;
	case 3: return UITextContentTypeNewPassword;
	case 4: return UITextContentTypeEmailAddress;
	case 5: return UITextContentTypeOneTimeCode;
	case 6: return UITextContentTypeName;
	case 7: return UITextContentTypeTelephoneNumber;
	case 8: return UITextContentTypeFullStreetAddress;
	case 9: return UITextContentTypePostalCode;
	}
	return (giodeHint & 0x7f) == 6 ? UITextContentTypePassword : nil;
}

- (BOOL)isSecureTextEntry {
	int k = giodeAutofillKind();
	return k == 2 || k == 3 || (k == 0 && (giodeHint & 0x7f) == 6);
}

// giode: the keyboard follows Gio's hints (key.InputHint: any, text,
// numeric, email, URL, telephone, password), and giode's plain flag
// turns off capitals and smart punctuation.
- (UIKeyboardType)keyboardType {
	switch (giodeHint & 0x7f) {
	case 2:
		return UIKeyboardTypeNumbersAndPunctuation;
	case 3:
		return UIKeyboardTypeEmailAddress;
	case 4:
		return UIKeyboardTypeURL;
	case 5:
		return UIKeyboardTypePhonePad;
	case 6:
		return UIKeyboardTypeASCIICapable;
	}
	return UIKeyboardTypeDefault;
}

- (UITextAutocapitalizationType)autocapitalizationType {
	int h = giodeHint & 0x7f;
	if ((giodeHint & 0x80) || h >= 2) {
		return UITextAutocapitalizationTypeNone;
	}
	return UITextAutocapitalizationTypeSentences;
}

- (UITextSmartQuotesType)smartQuotesType {
	return (giodeHint & 0x80) || (giodeHint & 0x7f) >= 2 ? UITextSmartQuotesTypeNo : UITextSmartQuotesTypeDefault;
}

- (UITextSmartDashesType)smartDashesType {
	return (giodeHint & 0x80) || (giodeHint & 0x7f) >= 2 ? UITextSmartDashesTypeNo : UITextSmartDashesTypeDefault;
}

- (UITextSmartInsertDeleteType)smartInsertDeleteType {
	return (giodeHint & 0x80) ? UITextSmartInsertDeleteTypeNo : UITextSmartInsertDeleteTypeDefault;
}

- (void)giodeState:(long *)st {
	if (self.handle == 0) {
		st[0] = st[1] = st[4] = 0;
		st[2] = st[3] = -1;
		return;
	}
	giodeTextState(self.handle, st);
}

- (NSString *)textInRange:(UITextRange *)range {
	NSInteger from, to;
	if (self.handle == 0 || !giodeRange(range, &from, &to)) {
		return @"";
	}
	return (__bridge_transfer NSString *)giodeTextIn(self.handle, from, to);
}

- (void)replaceRange:(UITextRange *)range withText:(NSString *)text {
	NSInteger from, to;
	if (self.handle == 0 || !giodeRange(range, &from, &to)) {
		return;
	}
	giodeReplaceText(self.handle, from, to, (__bridge CFTypeRef)(text != nil ? text : @""));
}

- (UITextRange *)selectedTextRange {
	long st[5];
	[self giodeState:st];
	return [GiodeTextRange from:st[0] to:st[1]];
}

- (void)setSelectedTextRange:(UITextRange *)range {
	NSInteger from, to;
	if (self.handle == 0 || !giodeRange(range, &from, &to)) {
		return;
	}
	giodeSetSelection(self.handle, from, to);
}

- (UITextRange *)markedTextRange {
	long st[5];
	[self giodeState:st];
	if (st[2] < 0) {
		return nil;
	}
	return [GiodeTextRange from:st[2] to:st[3]];
}

- (void)setMarkedText:(NSString *)markedText selectedRange:(NSRange)selectedRange {
	if (self.handle == 0) {
		return;
	}
	long start = -1, end = -1;
	if (selectedRange.location != NSNotFound) {
		start = (long)selectedRange.location;
		end = (long)(selectedRange.location + selectedRange.length);
	}
	giodeSetMarkedText(self.handle, (__bridge CFTypeRef)(markedText != nil ? markedText : @""), start, end);
}

- (void)unmarkText {
	if (self.handle != 0) {
		giodeUnmarkText(self.handle);
	}
}

- (UITextPosition *)beginningOfDocument {
	return [GiodeTextPosition at:0];
}

- (UITextPosition *)endOfDocument {
	long st[5];
	[self giodeState:st];
	return [GiodeTextPosition at:st[4]];
}

- (UITextRange *)textRangeFromPosition:(UITextPosition *)fromPosition toPosition:(UITextPosition *)toPosition {
	return [GiodeTextRange from:giodeOffset(fromPosition) to:giodeOffset(toPosition)];
}

- (UITextPosition *)positionFromPosition:(UITextPosition *)position offset:(NSInteger)offset {
	long st[5];
	[self giodeState:st];
	NSInteger o = giodeOffset(position) + offset;
	if (o < 0 || o > st[4]) {
		return nil;
	}
	return [GiodeTextPosition at:o];
}

- (UITextPosition *)positionFromPosition:(UITextPosition *)position inDirection:(UITextLayoutDirection)direction offset:(NSInteger)offset {
	switch (direction) {
	case UITextLayoutDirectionLeft:
		return [self positionFromPosition:position offset:-offset];
	case UITextLayoutDirectionRight:
		return [self positionFromPosition:position offset:offset];
	default:
		return nil;
	}
}

- (NSComparisonResult)comparePosition:(UITextPosition *)position toPosition:(UITextPosition *)other {
	NSInteger a = giodeOffset(position), b = giodeOffset(other);
	if (a < b) {
		return NSOrderedAscending;
	}
	if (a > b) {
		return NSOrderedDescending;
	}
	return NSOrderedSame;
}

- (NSInteger)offsetFromPosition:(UITextPosition *)from toPosition:(UITextPosition *)toPosition {
	return giodeOffset(toPosition) - giodeOffset(from);
}

- (UITextPosition *)positionWithinRange:(UITextRange *)range farthestInDirection:(UITextLayoutDirection)direction {
	NSInteger from, to;
	if (!giodeRange(range, &from, &to)) {
		return nil;
	}
	if (direction == UITextLayoutDirectionLeft || direction == UITextLayoutDirectionUp) {
		return [GiodeTextPosition at:from];
	}
	return [GiodeTextPosition at:to];
}

- (UITextRange *)characterRangeByExtendingPosition:(UITextPosition *)position inDirection:(UITextLayoutDirection)direction {
	NSInteger o = giodeOffset(position);
	if (direction == UITextLayoutDirectionLeft || direction == UITextLayoutDirectionUp) {
		return [GiodeTextRange from:MAX(o-1, 0) to:o];
	}
	long st[5];
	[self giodeState:st];
	return [GiodeTextRange from:o to:MIN(o+1, (NSInteger)st[4])];
}

- (NSWritingDirection)baseWritingDirectionForPosition:(UITextPosition *)position inDirection:(UITextStorageDirection)direction {
	return NSWritingDirectionNatural;
}

- (void)setBaseWritingDirection:(NSWritingDirection)writingDirection forRange:(UITextRange *)range {
}

- (CGRect)giodeCaret {
	if (self.handle == 0) {
		return CGRectZero;
	}
	double r[4];
	giodeCaretRect(self.handle, r);
	CGFloat s = self.contentScaleFactor;
	if (s <= 0) {
		s = 1;
	}
	return CGRectMake(r[0]/s, r[1]/s, MAX(r[2]/s, 2), r[3]/s);
}

- (CGRect)firstRectForRange:(UITextRange *)range {
	return [self giodeCaret];
}

- (CGRect)caretRectForPosition:(UITextPosition *)position {
	return [self giodeCaret];
}

- (NSArray<UITextSelectionRect *> *)selectionRectsForRange:(UITextRange *)range {
	return @[];
}

- (UITextPosition *)closestPositionToPoint:(CGPoint)point {
	return [self selectedTextRange].end;
}

- (UITextPosition *)closestPositionToPoint:(CGPoint)point withinRange:(UITextRange *)range {
	return range.end;
}

- (UITextRange *)characterRangeAtPoint:(CGPoint)point {
	return nil;
}

- (void)onUpArrow {`,
	},
}
