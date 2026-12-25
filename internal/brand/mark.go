// Package brand draws HShell’s mark at its final physical pixel size.
package brand

import (
	"image"
	"image/color"
	"math"
)

// DisplayName is also embedded as the EXE description in winres.json.
const DisplayName = "HShell 远程终端"

type rgb struct{ r, g, b float64 }

func mix(a, b rgb, t float64) rgb {
	t = min(1, max(0, t))
	return rgb{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}
}
func bar(x, y, ax, ay, bx, by, r float64) bool {
	dx, dy := bx-ax, by-ay
	u := max(0, min(1, ((x-ax)*dx+(y-ay)*dy)/(dx*dx+dy*dy)))
	a, b := ax+dx*u-x, ay+dy*u-y
	return a*a+b*b <= r*r
}
func shade(x, y float64, size int) (rgb, bool) {
	tiny := size <= 24
	// A continuous rounded tile with a thin lower lip and a soft highlight.
	dx, dy := math.Abs(x-128), math.Abs(y-128)
	inset := 4.
	if tiny {
		inset = 0
	}
	rad := 128 - inset
	u, v := dx/rad, dy/rad
	d := u*u*u*u*u + v*v*v*v*v
	if d >= 1 {
		return rgb{}, false
	}
	bg := mix(rgb{28, 155, 255}, rgb{7, 47, 183}, (y+.21*x-18)/260)
	bg = mix(bg, rgb{12, 231, 248}, (145-x*.55-y)/182)
	bg = mix(bg, rgb{68, 42, 216}, (x*.7+y-245)/245)
	wave := (x - 92) / 256
	level := 165 - 75*wave - 140*wave*wave
	if y > level {
		bg = mix(bg, rgb{14, 18, 153}, .12*(x/256+.33))
	}
	if y > level+34+50*wave {
		bg = mix(bg, rgb{0, 152, 255}, .33*(256-x)/256)
	}
	if d > .89 && !tiny {
		bg = mix(bg, rgb{206, 252, 255}, .43*(1-y/210))
	}
	if d > .78 && !tiny {
		bg = mix(bg, rgb{0, 40, 146}, .50*(y/170-.5))
	}
	// At 16–24 px a translucent stroke can disappear on the light blue
	// highlight. Keep the chevron bright, and align both horizontal edges
	// of the cursor with the pixel grid of the actual Windows icon.
	white := rgb{255, 255, 255}
	if tiny {
		bg = mix(bg, rgb{0, 45, 166}, .21)
		if bar(x, y, 59, 69, 122, 128, 18) || bar(x, y, 59, 187, 122, 128, 18) {
			return white, true
		}
		step := 256 / float64(size)
		weight := math.Round(float64(size) / 8)
		baseline := step*math.Round(185/step-weight/2) + step*weight/2
		if bar(x, y, 146, baseline, 204, baseline, step*weight/2) {
			return rgb{119, 255, 242}, true
		}
		return bg, true
	}
	cyan := mix(rgb{42, 242, 230}, rgb{155, 255, 252}, x/215)

	r := 15.5
	if bar(x, y, 64, 183, 124, 128, r) {
		bg = mix(rgb{207, 246, 255}, rgb{91, 192, 255}, (x-60)/64)
	}
	if bar(x, y, 64, 73, 124, 128, r) {
		bg = white
	}
	if bar(x, y, 147, 183, 199, 183, r-2) {
		bg = cyan
	}
	return bg, true
}

// Render supersamples edges in the target grid. A slightly heavier weight
// keeps the prompt legible in the Windows notification area.
func Render(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	n := 6
	if size < 36 {
		n = 12
	}
	if size > 128 {
		n = 4
	}
	step := 256. / float64(n*size)
	for y := range size {
		for x := range size {
			var col rgb
			var count float64
			for sy := range n {
				for sx := range n {
					value, ok := shade((float64(x*n+sx)+.5)*step, (float64(y*n+sy)+.5)*step, size)
					if ok {
						col.r += value.r
						col.g += value.g
						col.b += value.b
						count++
					}
				}
			}
			if count > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(col.r/count + .5), uint8(col.g/count + .5), uint8(col.b/count + .5), uint8(255*count/float64(n*n) + .5)})
			}
		}
	}
	return img
}
