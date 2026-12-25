//go:build ignore

// Run from the project root with go run tools/art/appicon.go.
package main

import (
	"image"
	"image/png"
	"os"

	"github.com/HeGuanhao/HShell/internal/brand"
	"github.com/tc-hib/winres"
)

func write(name string, encode func(*os.File) error) {
	f, err := os.Create(name)
	if err != nil {
		panic(err)
	}
	err = encode(f)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		panic(err)
	}
}
func main() {
	// Render every Windows size independently, including fractional scaling.
	var images []image.Image
	for _, n := range []int{256, 128, 96, 80, 72, 64, 56, 48, 44, 40, 36, 32, 28, 24, 20, 16} {
		images = append(images, brand.Render(n))
	}
	icons, err := winres.NewIconFromImages(images)
	if err != nil {
		panic(err)
	}
	write("winres/icon.ico", func(f *os.File) error { return icons.SaveICO(f) })
	write("winres/icon.png", func(f *os.File) error { return png.Encode(f, images[0]) })
}
