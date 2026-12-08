package giopatch

// TagFrame is the build tag of builds against patches with
// app.GiodeSetWindowCreated (revision 25 on).
const TagFrame = "giode_gio9"

// windowsFrame lets the app style a new Windows window's frame before
// it's first shown: Gio shows the window in Configure, before the app
// gets its handle with the view event, so a dark title bar or a caption
// color came on only after the window was on screen in the default,
// white look.
var windowsFrame = []patch{
	{
		file: "app/giode_frame_windows.go",
		new: `// Added by giode's Gio patches: a new window's frame styled before it's
// shown.

package app

// giodeWindowCreated is GiodeSetWindowCreated's function.
var giodeWindowCreated func(w *Window, hwnd uintptr)

// GiodeSetWindowCreated sets f, run on a new window's thread right after
// Windows creates it, hidden, and before it's first shown, with the
// window and its HWND: to set the frame's DWM attributes, which a shown
// window only takes on its next caption redraw. Call it before creating
// windows.
func GiodeSetWindowCreated(f func(w *Window, hwnd uintptr)) {
	giodeWindowCreated = f
}
`,
	},
	{
		file: "app/os_windows.go",
		old: `		winMap.Store(w.hwnd, w)
		defer winMap.Delete(w.hwnd)
		w.Configure(options)`,
		new: `		winMap.Store(w.hwnd, w)
		defer winMap.Delete(w.hwnd)
		// giode: style the frame while the window is still hidden.
		if f := giodeWindowCreated; f != nil {
			f(win.w, uintptr(w.hwnd))
		}
		w.Configure(options)`,
	},
}
