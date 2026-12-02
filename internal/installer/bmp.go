package installer

import (
	"image"
	"image/color"
	"os"

	"golang.org/x/image/bmp"
	"golang.org/x/image/draw"
)

// writeBMP converts the PNG or JPEG at src to a 24-bit BMP at dst, the
// only pictures NSIS shows, on white where it's transparent. With fill
// it's exactly w by h, scaled to cover and cropped from the middle;
// otherwise it's scaled down to fit w by h, keeping its shape. It
// returns the picture's size.
func writeBMP(src, dst string, w, h int, fill bool) (image.Point, error) {
	f, err := os.Open(src)
	if err != nil {
		return image.Point{}, err
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return image.Point{}, err
	}
	sb := img.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	var size image.Point
	from := sb
	if fill {
		size = image.Pt(w, h)
		// The middle of the picture, in the target's shape.
		if sw/sh > float64(w)/float64(h) {
			cw := int(sh * float64(w) / float64(h))
			from = image.Rect(sb.Min.X+(sb.Dx()-cw)/2, sb.Min.Y, sb.Min.X+(sb.Dx()-cw)/2+cw, sb.Max.Y)
		} else {
			ch := int(sw * float64(h) / float64(w))
			from = image.Rect(sb.Min.X, sb.Min.Y+(sb.Dy()-ch)/2, sb.Max.X, sb.Min.Y+(sb.Dy()-ch)/2+ch)
		}
	} else {
		k := min(1, float64(w)/sw, float64(h)/sh)
		size = image.Pt(max(1, int(sw*k+0.5)), max(1, int(sh*k+0.5)))
	}
	out := image.NewRGBA(image.Rectangle{Max: size})
	draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(out, out.Bounds(), img, from, draw.Over, nil)
	o, err := os.Create(dst)
	if err != nil {
		return image.Point{}, err
	}
	if err := bmp.Encode(o, out); err != nil {
		o.Close()
		return image.Point{}, err
	}
	return size, o.Close()
}
