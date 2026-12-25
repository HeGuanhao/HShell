//go:build ignore

// Generate from the project root with go run tools/art/appicon.go.
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

func stroke(x, y, a, b, c, d float64) bool {
	dx, dy := c-a, d-b
	k := min(1, max(0, ((x-a)*dx+(y-b)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(x-a-dx*k, y-b-dy*k) < 11.8
}
func main() {
	img := image.NewNRGBA(image.Rect(0, 0, 256, 256))
	for y := range 256 {
		for x := range 256 {
			var r, g, b, n float64
			for sy := range 4 {
				for sx := range 4 {
					u, v := float64(x)+float64(sx)/4, float64(y)+float64(sy)/4
					if math.Hypot(max(0, math.Abs(u-128)-70), max(0, math.Abs(v-128)-70)) > 52 {
						continue
					}
					t := (u*.33 + v*.67) / 256
					R, G, B := 68-60*t, 179-99*t, 255-37*t
					if stroke(u, v, 64, 76, 114, 126) || stroke(u, v, 114, 126, 64, 176) {
						R = 255
						G = 255
						B = 255
					}
					if stroke(u, v, 136, 177, 196, 177) {
						R = 171
						G = 251
						B = 255
					}
					r += R
					g += G
					b += B
					n++
				}
			}
			if n > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / n), uint8(g / n), uint8(b / n), uint8(255 * n / 16)})
			}
		}
	}
	f, e := os.Create("winres/icon.png")
	if e != nil {
		panic(e)
	}
	defer f.Close()
	if e = png.Encode(f, img); e != nil {
		panic(e)
	}
}
