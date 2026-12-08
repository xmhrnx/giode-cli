package giopatch

// TagClear is the build tag of builds against patches with
// Window.GiodeSetClearColor (revision 26 on).
const TagClear = "giode_gio10"

// clearColor lets the app choose what a window's frames are cleared to,
// where Gio clears to opaque white: a window whose content runs under
// its title bar on Windows leaves the caption buttons' place clear for
// the backdrop, and white showed there on the first frames.
var clearColor = []patch{
	{
		file: "app/giode_clear.go",
		new: `// Added by giode's Gio patches: a window's clear color.

package app

import (
	"image/color"
	"sync/atomic"
)

// giodeClear holds GiodeSetClearColor's color, with bit 32 set; 0 for
// none.
type giodeClear struct{ v atomic.Uint64 }

// GiodeSetClearColor sets the color the window's frames are cleared to
// before the UI is drawn, opaque white by default: transparent for a
// window whose frame shows through where the UI leaves it clear. Call it
// from any goroutine; it applies from the next frame on.
func (w *Window) GiodeSetClearColor(c color.NRGBA) {
	w.giodeClear.v.Store(1<<32 | uint64(c.R)<<24 | uint64(c.G)<<16 | uint64(c.B)<<8 | uint64(c.A))
}

// giodeClearColor is GiodeSetClearColor's color, if it was called.
func (w *Window) giodeClearColor() (color.NRGBA, bool) {
	v := w.giodeClear.v.Load()
	if v == 0 {
		return color.NRGBA{}, false
	}
	return color.NRGBA{R: uint8(v >> 24), G: uint8(v >> 16), B: uint8(v >> 8), A: uint8(v)}, true
}
`,
	},
	{
		file: "app/window.go",
		old: `	ctx context
	gpu gpu.GPU
`,
		new: `	ctx context
	gpu gpu.GPU
	// giode: GiodeSetClearColor's color.
	giodeClear giodeClear
`,
	},
	{
		file: "app/window.go",
		old: `	} else {
		w.gpu.Clear(color.NRGBA{A: 0xff, R: 0xff, G: 0xff, B: 0xff})
	}`,
		new: `	} else if c, ok := w.giodeClearColor(); ok {
		// giode: the window's own clear color.
		w.gpu.Clear(c)
	} else {
		w.gpu.Clear(color.NRGBA{A: 0xff, R: 0xff, G: 0xff, B: 0xff})
	}`,
	},
}
