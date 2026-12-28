package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/draw"
	"image/png"
	"strings"
	"unicode/utf16"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/brand"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// All layout dimensions are at 96 DPI. Coordinates are scaled at the boundary
// to keep neighboring rectangles aligned after moving between displays.
type rect struct{ x, y, w, h int }

func (r rect) right() int        { return r.x + r.w }
func (r rect) bottom() int       { return r.y + r.h }
func (r rect) in(x, y int) bool  { return x >= r.x && x < r.right() && y >= r.y && y < r.bottom() }
func (r rect) pad(x, y int) rect { return rect{r.x + x, r.y + y, r.w - 2*x, r.h - 2*y} }
func (r rect) grow(n int) rect   { return r.pad(-n, -n) }
func (r rect) cut(b rect) rect {
	x, y := max(r.x, b.x), max(r.y, b.y)
	return rect{x, y, max(0, min(r.right(), b.right())-x), max(0, min(r.bottom(), b.bottom())-y)}
}
func clamp(x, lo, hi int) int { return max(lo, min(hi, x)) }
func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

type ink uint32

const (
	white     ink = 0xffffff
	blue      ink = 0x2075e6
	green     ink = 0x13a77d
	red       ink = 0xd8454c
	amber     ink = 0xee9b31
	faint     ink = 0xe8eff7
	border    ink = 0xd6e1ed
	panel     ink = 0xf4f7fb
	rail      ink = 0xf9fbfe
	textColor ink = 0x20395c
	label     ink = 0x516984
	dim       ink = 0x788ea9
	hint      ink = 0x94a6bd
	pale      ink = 0xeaf3ff
	navy      ink = 0x0f2035
	darkBar   ink = 0x0a192c
	soft      ink = 0xafc5df
	sky       ink = 0x69b0fc
)

func bgr(i ink) win.COLORREF { return win.COLORREF((i&255)<<16 | i&0xff00 | i>>16&255) }
func wide(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	return p
}
func readWide(s []uint16) string { return windows.UTF16ToString(s) }

var (
	gdi      = windows.NewLazySystemDLL("gdi32.dll")
	user     = windows.NewLazySystemDLL("user32.dll")
	dcBrush  = gdi.NewProc("SetDCBrushColor")
	dcPen    = gdi.NewProc("SetDCPenColor")
	extText  = gdi.NewProc("ExtTextOutW")
	fillRect = user.NewProc("FillRect")
)

//go:embed assets/harbor.png
var harborPNG []byte

//go:embed assets/harbor-day.png
var daylightPNG []byte

//go:embed assets/icons.png
var iconsPNG []byte

//go:embed assets/icons.txt
var iconNames string

type bitmap struct {
	dc    win.HDC
	bmp   win.HBITMAP
	prior win.HGDIOBJ
	data  unsafe.Pointer
	w, h  int32
}

func (b *bitmap) release() {
	if b.dc != 0 {
		win.SelectObject(b.dc, b.prior)
		win.DeleteObject(win.HGDIOBJ(b.bmp))
		win.DeleteDC(b.dc)
	}
	*b = bitmap{}
}
func (b *bitmap) create(dc win.HDC, w, h int32) bool {
	if b.dc != 0 && w == b.w && h == b.h {
		return true
	}
	b.release()
	if w < 1 || h < 1 || int64(w)*int64(h) > 48100000 {
		return false
	}
	var info win.BITMAPINFOHEADER
	info.BiSize = uint32(unsafe.Sizeof(info))
	info.BiWidth = w
	info.BiHeight = -h
	info.BiPlanes = 1
	info.BiBitCount = 32
	b.bmp = win.CreateDIBSection(dc, &info, win.DIB_RGB_COLORS, &b.data, 0, 0)
	if b.bmp == 0 {
		return false
	}
	b.dc = win.CreateCompatibleDC(dc)
	if b.dc == 0 {
		win.DeleteObject(win.HGDIOBJ(b.bmp))
		*b = bitmap{}
		return false
	}
	b.prior = win.SelectObject(b.dc, win.HGDIOBJ(b.bmp))
	b.w = w
	b.h = h
	win.SetBkMode(b.dc, win.TRANSPARENT)
	return true
}
func (b *bitmap) load(dc win.HDC, data []byte) bool {
	if b.dc != 0 {
		return true
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	bounds := src.Bounds()
	if !b.create(dc, int32(bounds.Dx()), int32(bounds.Dy())) {
		return false
	}
	buf := unsafe.Slice((*byte)(b.data), int(b.w)*int(b.h)*4)
	dst := &image.RGBA{Pix: buf, Stride: int(b.w) * 4, Rect: bounds}
	draw.Draw(dst, bounds, src, bounds.Min, draw.Src)
	for i := 0; i < len(buf); i += 4 {
		buf[i], buf[i+2] = buf[i+2], buf[i]
	}
	return true
}

type fontKey struct {
	size  int
	style int
}

const (
	normal    = 0
	bold      = 1
	mono      = 2
	italic    = 4
	underline = 8
	strike    = 16
)

type canvas struct {
	historyRow uv.Line
	dpi        int
	bitmap
	harbor, icons                  bitmap
	daylight                       bool
	homeLogo, aboutLogo, smallLogo bitmap
	glyph                          map[string]int
	mask                           *image.Alpha
	cache                          map[glyphStyle]win.POINT
	fonts                          map[fontKey]win.HFONT
	families                       [len(fontChoices)]privateFamily
	live, sample                   gridFonts
}

func (c *canvas) freeFonts() {
	for _, f := range c.fonts {
		win.DeleteObject(win.HGDIOBJ(f))
	}
	c.fonts = nil
}
func (c *canvas) close() {
	c.releaseGrid()
	c.release()
	c.icons.release()
	c.harbor.release()
	c.releaseLogos()
	c.freeFonts()
}
func (c *canvas) releaseLogos() {
	c.homeLogo.release()
	c.aboutLogo.release()
	c.smallLogo.release()
}

// Win32's icon and AlphaBlend stretch paths can both use nearest-neighbour
// sampling. Keep one bitmap per role, each at the final physical resolution.
func (c *canvas) logo(b *bitmap, x, y, size int) {
	n := c.px(size)
	if n <= 0 || n > 512 {
		return
	}
	if b.dc == 0 || b.w != n {
		if !b.create(c.dc, n, n) {
			return
		}
		src := brand.Render(int(n))
		pixels := unsafe.Slice((*byte)(b.data), int(n)*int(n)*4)
		for j := 0; j < len(pixels); j += 4 {
			alpha := int(src.Pix[j+3])
			for k := 0; k < 3; k++ {
				pixels[j+k] = byte((int(src.Pix[j+2-k])*alpha + 127) / 255)
			}
			pixels[j+3] = byte(alpha)
		}
	}
	win.AlphaBlend(c.dc, c.px(x), c.px(y), n, n, b.dc, 0, 0, n, n, win.BLENDFUNCTION{SourceConstantAlpha: 255, AlphaFormat: win.AC_SRC_ALPHA})
}

func (c *canvas) px(x int) int32 {
	if x < 0 {
		return -c.px(-x)
	}
	return int32((x*c.dpi + 48) / 96)
}
func (c *canvas) logical(x int32) int { return int(x) * 96 / max(1, c.dpi) }
func (c *canvas) bounds(r rect) win.RECT {
	return win.RECT{Left: c.px(r.x), Top: c.px(r.y), Right: c.px(r.right()), Bottom: c.px(r.bottom())}
}
func (c *canvas) size(dc win.HDC, w, h int32, dpi int) bool {
	if c.dpi != dpi {
		c.freeFonts()
		c.icons.release()
		c.releaseLogos()
		c.cache = nil
		c.dpi = dpi
	}
	if !c.create(dc, w, h) {
		return false
	}
	if c.glyph == nil {
		c.glyph = map[string]int{}
		for i, name := range strings.Fields(iconNames) {
			c.glyph[name] = i
		}
		if sheet, err := png.Decode(bytes.NewReader(iconsPNG)); err == nil {
			c.mask = image.NewAlpha(sheet.Bounds())
			draw.Draw(c.mask, sheet.Bounds(), sheet, image.Point{}, draw.Src)
		}
	}
	return true
}
func (c *canvas) clip(r rect) int32 {
	n := win.SaveDC(c.dc)
	b := c.bounds(r)
	win.IntersectClipRect(c.dc, b.Left, b.Top, b.Right, b.Bottom)
	return n
}
func (c *canvas) restore(level int32) { win.RestoreDC(c.dc, level) }
func (c *canvas) fill(r rect, color ink) {
	if r.w < 1 || r.h < 1 {
		return
	}
	b := c.bounds(r)
	dcBrush.Call(uintptr(c.dc), uintptr(bgr(color)))
	fillRect.Call(uintptr(c.dc), uintptr(unsafe.Pointer(&b)), uintptr(win.GetStockObject(win.DC_BRUSH)))
}
func (c *canvas) box(r rect, color, edge ink, radius int) {
	if r.w < 1 || r.h < 1 {
		return
	}
	b := c.bounds(r)
	win.SelectObject(c.dc, win.GetStockObject(win.DC_BRUSH))
	dcBrush.Call(uintptr(c.dc), uintptr(bgr(color)))
	if color == edge {
		win.SelectObject(c.dc, win.GetStockObject(win.NULL_PEN))
	} else {
		win.SelectObject(c.dc, win.GetStockObject(win.DC_PEN))
		dcPen.Call(uintptr(c.dc), uintptr(bgr(edge)))
	}
	if radius > 0 {
		d := c.px(2 * radius)
		win.RoundRect(c.dc, b.Left, b.Top, b.Right, b.Bottom, d, d)
	} else {
		win.Rectangle_(c.dc, b.Left, b.Top, b.Right, b.Bottom)
	}
}
func (c *canvas) dot(x, y, radius int, color ink) {
	win.SelectObject(c.dc, win.GetStockObject(win.DC_BRUSH))
	win.SelectObject(c.dc, win.GetStockObject(win.NULL_PEN))
	dcBrush.Call(uintptr(c.dc), uintptr(bgr(color)))
	win.Ellipse(c.dc, c.px(x-radius), c.px(y-radius), c.px(x+radius), c.px(y+radius))
}
func (c *canvas) line(x, y, x2, y2 int, color ink) {
	win.SelectObject(c.dc, win.GetStockObject(win.DC_PEN))
	dcPen.Call(uintptr(c.dc), uintptr(bgr(color)))
	pair := [2]win.POINT{{X: c.px(x), Y: c.px(y)}, {X: c.px(x2), Y: c.px(y2)}}
	win.Polyline(c.dc, unsafe.Pointer(&pair[0]), 2)
}
func (c *canvas) font(size, style int) win.HFONT {
	if c.fonts == nil {
		c.fonts = map[fontKey]win.HFONT{}
	}
	k := fontKey{size, style}
	if f := c.fonts[k]; f != 0 {
		return f
	}
	face := "Microsoft YaHei UI"
	if style&mono != 0 {
		face = "Consolas"
	}
	f := c.makeFont(face, size, style)
	c.fonts[k] = f
	return f
}
func (c *canvas) makeFont(face string, size, style int) win.HFONT {
	lf := win.LOGFONT{LfHeight: -c.px(size), LfCharSet: win.DEFAULT_CHARSET, LfWeight: 400, LfQuality: win.CLEARTYPE_QUALITY}
	if style&bold != 0 {
		lf.LfWeight = 700
	}
	if style&italic != 0 {
		lf.LfItalic = 1
	}
	if style&underline != 0 {
		lf.LfUnderline = 1
	}
	if style&strike != 0 {
		lf.LfStrikeOut = 1
	}
	copy(lf.LfFaceName[:], utf16.Encode([]rune(face)))
	return win.CreateFontIndirect(&lf)
}

const (
	left   uint32 = win.DT_LEFT
	center uint32 = win.DT_CENTER
	right  uint32 = win.DT_RIGHT
)

func (c *canvas) text(r rect, s string, size, style int, color ink, align uint32) {
	if s == "" || r.w < 2 || r.h < 1 {
		return
	}
	b := c.bounds(r)
	str := wide(s)
	prev := win.SelectObject(c.dc, win.HGDIOBJ(c.font(size, style)))
	win.SetTextColor(c.dc, bgr(color))
	win.DrawTextEx(c.dc, str, -1, &b, win.DT_SINGLELINE|win.DT_VCENTER|win.DT_END_ELLIPSIS|win.DT_NOPREFIX|align, nil)
	win.SelectObject(c.dc, prev)
}
func (c *canvas) measure(s string, size, style int) int {
	if s == "" {
		return 0
	}
	var extent win.SIZE
	data := utf16.Encode([]rune(s))
	prev := win.SelectObject(c.dc, win.HGDIOBJ(c.font(size, style)))
	win.GetTextExtentPoint32(c.dc, &data[0], int32(len(data)), &extent)
	win.SelectObject(c.dc, prev)
	return c.logical(extent.CX) + 1
}

type glyphStyle struct {
	index, size int
	color       ink
}

// All symbols share a single premultiplied DIB. Rasterise each requested tint
// and size just once per monitor DPI. Area averaging avoids the jagged edges
// of stretching the 48px source through AlphaBlend's nearest-neighbour filter.
func (c *canvas) symbol(r rect, name string, color ink) {
	index, ok := c.glyph[name]
	if !ok || c.mask == nil || r.w <= 0 || r.h <= 0 {
		return
	}
	b := c.bounds(r)
	size := min(int(b.Right-b.Left), int(b.Bottom-b.Top))
	tile := int(c.px(20))
	if size < 1 || size > tile {
		return
	}
	style := glyphStyle{index, size, color}
	point, ok := c.cache[style]
	if !ok {
		if c.icons.dc == 0 {
			if !c.icons.create(c.dc, int32(tile*16), int32(tile*12)) {
				return
			}
			c.cache = make(map[glyphStyle]win.POINT)
		}
		if len(c.cache) >= 16*12 {
			// This only happens for many different sizes across themes.
			gdi.NewProc("GdiFlush").Call()
			clear(c.cache)
		}
		slot := len(c.cache)
		point = win.POINT{X: int32((slot % 16) * tile), Y: int32((slot / 16) * tile)}
		c.cache[style] = point
		c.rasterSymbol(style, point)
	}
	side := int32(size)
	x, y := b.Left+(b.Right-b.Left-side)/2, b.Top+(b.Bottom-b.Top-side)/2
	win.AlphaBlend(c.dc, x, y, side, side, c.icons.dc, point.X, point.Y, side, side, win.BLENDFUNCTION{SourceConstantAlpha: 255, AlphaFormat: win.AC_SRC_ALPHA})
}

func (c *canvas) rasterSymbol(s glyphStyle, pt win.POINT) {
	src, n := c.mask, s.size
	side := src.Rect.Dy()
	if (s.index+1)*side > src.Rect.Dx() {
		return
	}
	out := unsafe.Slice((*uint32)(c.icons.data), int(c.icons.w)*int(c.icons.h))
	rgb := uint32(s.color)
	for y := range n {
		y0, y1 := y*side, (y+1)*side
		line := int(c.icons.w)*(int(pt.Y)+y) + int(pt.X)
		for x := range n {
			x0, x1 := x*side, (x+1)*side
			sum := 0
			for sy := y0 / n; sy*n < y1; sy++ {
				dy := min(y1, (sy+1)*n) - max(y0, sy*n)
				offset := sy*src.Stride + s.index*side
				for sx := x0 / n; sx*n < x1; sx++ {
					dx := min(x1, (sx+1)*n) - max(x0, sx*n)
					sum += int(src.Pix[offset+sx]) * dx * dy
				}
			}
			a := uint32((sum + side*side/2) / (side * side))
			out[line+x] = a<<24 | ((rgb>>16)*a/255)<<16 | ((rgb>>8&255)*a/255)<<8 | (rgb&255)*a/255
		}
	}
}
func (c *canvas) wallpaper(r rect, day bool) {
	if day != c.daylight {
		c.harbor.release()
		c.daylight = day
	}
	data, base := harborPNG, navy
	if day {
		data, base = daylightPNG, white
	}
	if !c.harbor.load(c.dc, data) {
		c.fill(r, base)
		return
	}
	b := c.bounds(r)
	w, h := b.Right-b.Left, b.Bottom-b.Top
	if w < 1 || h < 1 {
		return
	}
	sw, sh := c.harbor.w, c.harbor.h
	if sw*h > sh*w {
		sw = max(1, sh*w/h)
	} else {
		sh = max(1, sw*h/w)
	}
	win.AlphaBlend(c.dc, b.Left, b.Top, w, h, c.harbor.dc, c.harbor.w-sw, (c.harbor.h-sh)/2, sw, sh, win.BLENDFUNCTION{SourceConstantAlpha: 255})
}
