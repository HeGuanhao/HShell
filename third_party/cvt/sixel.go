package cvt

import (
	"fmt"
	"image"
	"math"
	"math/bits"
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

// sixelDisplayMode is DECSDM: when set, sixel images go to the top-left corner
// of the screen without scrolling it.
const sixelDisplayMode = ansi.DECMode(80) // ?80

// The limits of sixel images. An image is at most sixelMaxPixels wide and
// high, once rounded up to whole cells, so one takes at most 64 MiB.
// sixelMaxWork bounds the pixels columns a single image draws, which data can
// make a lot larger than the image by drawing over it.
const (
	sixelMaxPixels    = 4096
	sixelMaxRegisters = 1024
	sixelMaxWork      = 1 << 25
)

// sixelMaxData is the most data of a sixel image that is kept. The parser
// keeps 4 MiB of a sequence, which the photos that libsixel encodes go over
// from about 2500 pixels wide, so the data of sixel images is collected apart,
// up to a few times what a photo of the largest size takes. It is a variable
// for the tests.
var sixelMaxData = 64 << 20

// defaultSixelPalette is the initial color registers of xterm: the first 16
// are those of the VT340, in percent, and the others are black.
var defaultSixelPalette = func() (p [sixelMaxRegisters][4]byte) {
	for i := range p {
		p[i][3] = 255
	}
	for i, c := range [16][3]int{
		{0, 0, 0},
		{20, 20, 80},
		{80, 13, 13},
		{20, 80, 20},
		{80, 20, 80},
		{20, 80, 80},
		{80, 80, 20},
		{53, 53, 53},
		{26, 26, 26},
		{33, 33, 60},
		{60, 26, 26},
		{33, 60, 33},
		{60, 33, 60},
		{33, 60, 60},
		{60, 60, 33},
		{80, 80, 80},
	} {
		p[i] = [4]byte{sixelByte(c[0]), sixelByte(c[1]), sixelByte(c[2]), 255}
	}
	return p
}()

// sixelByte scales a color component from percent to 0-255.
func sixelByte(percent int) byte {
	return byte(min(max((percent*255+50)/100, 0), 255))
}

// sixelHLS converts a color in the HLS space of DEC, where the hue is 0° for
// blue, 120° for red and 240° for green, to percents of red, green and blue.
// It is the conversion of xterm.
func sixelHLS(h, l, s int) (r, g, b int) {
	if s == 0 {
		return l, l, l
	}
	h = (h + 240) % 360 // rotate so that blue is at 0°
	lv, sv := float64(l)/100, float64(s)/100
	c := (1 - math.Abs(2*lv-1)) * sv
	x := (60 - math.Abs(float64(h%120-60))) / 60 * c
	m := lv - c/2
	var rf, gf, bf float64
	switch h / 60 {
	case 0:
		rf, gf = c, x
	case 1:
		rf, gf = x, c
	case 2:
		gf, bf = c, x
	case 3:
		gf, bf = x, c
	case 4:
		rf, bf = x, c
	default:
		rf, bf = c, x
	}
	pct := func(v float64) int { return min(max(int((v+m)*100+0.5), 0), 100) }
	return pct(rf), pct(gf), pct(bf)
}

// sixelParams reads the numbers separated by semicolons at data[i:], leaving
// out the white space. It returns how many there are, which may be more than
// the length of ps, where an empty one is -1, and the index of what follows.
func sixelParams(data []byte, i int, ps *[5]int) (n, next int) {
	*ps = [5]int{-1, -1, -1, -1, -1}
	cur := -1
	add := func() {
		if n < len(ps) {
			ps[n] = cur
		}
		n++
		cur = -1
	}
	for ; i < len(data); i++ {
		switch c := data[i]; {
		case c >= '0' && c <= '9':
			cur = max(cur, 0)
			if cur < 1<<24 {
				cur = cur*10 + int(c-'0')
			}
		case c == ';':
			add()
		case c == 0 || c == ' ' || c >= '\t' && c <= '\r':
		default:
			if cur >= 0 || n > 0 {
				add()
			}
			return n, i
		}
	}
	if cur >= 0 || n > 0 {
		add()
	}
	return n, i
}

// sixelDecoder decodes sixel data as xterm does. It goes over the data twice,
// first to measure the image, and then to draw it, so that the image is only
// allocated at the size it ends up with.
type sixelDecoder struct {
	// The limits, in pixels, and the number of color registers.
	maxW, maxH, registers int
	// transparent is set when the pixels the data does not draw are kept
	// transparent, rather than filled with the first color register.
	transparent bool

	// pix and stride are where to draw, which is nowhere when measuring.
	pix    []byte
	stride int

	// What the data draws: its size, which is that of the raster attributes at
	// the least, whether there is any image, and the bottom of the last row
	// that is followed by a graphic newline.
	w, h       int
	valid      bool
	bandBottom int

	palette  [sixelMaxRegisters][4]byte
	cur      int // the current color register
	col, row int
	work     int
}

// run decodes data.
func (d *sixelDecoder) run(data []byte) {
	d.w, d.h, d.bandBottom, d.valid = 0, 0, 0, false
	d.palette = defaultSixelPalette
	d.cur = 3 % d.registers
	d.col, d.row, d.work = 0, 0, 0
	var ps [5]int
	for i := 0; i < len(data) && d.work <= sixelMaxWork; i++ {
		switch c := data[i]; {
		case c >= '?' && c <= '~':
			d.put(int(c-'?'), 1)
		case c == '!':
			_, i = sixelParams(data, i+1, &ps)
			// Anything but a sixel after the count is dropped.
			if i < len(data) && data[i] >= '?' && data[i] <= '~' {
				d.put(int(data[i]-'?'), max(ps[0], 1))
			}
		case c == '#':
			var n int
			n, i = sixelParams(data, i+1, &ps)
			i--
			if ps[0] >= 0 {
				d.cur = ps[0] % d.registers
				if n == 5 {
					d.define(ps[1], ps[2], ps[3], ps[4])
				}
			}
		case c == '"':
			var n int
			n, i = sixelParams(data, i+1, &ps)
			i--
			// Like xterm, a raster over the limit is ignored, and one that
			// goes past the edge of the screen is cut there with the image.
			if n >= 4 && ps[2] <= sixelMaxPixels && ps[3] <= sixelMaxPixels {
				d.w, d.h = max(d.w, min(ps[2], d.maxW)), max(d.h, min(ps[3], d.maxH))
			}
		case c == '$':
			d.col = 0
		case c == '-':
			d.bandBottom = max(d.bandBottom, d.row+min(6, d.h-d.row))
			d.col, d.row = 0, d.row+6
		}
	}
}

// define sets the current color register, ignoring invalid colors like xterm.
func (d *sixelDecoder) define(space, c1, c2, c3 int) {
	var r, g, b int
	switch {
	case c1 < 0 || c2 < 0 || c3 < 0:
		return
	case space == 1 && c1 <= 360 && c2 <= 100 && c3 <= 100:
		r, g, b = sixelHLS(c1, c2, c3)
	case space == 2 && c1 <= 100 && c2 <= 100 && c3 <= 100:
		r, g, b = c1, c2, c3
	default:
		return
	}
	d.palette[d.cur] = [4]byte{sixelByte(r), sixelByte(g), sixelByte(b), 255}
}

// put draws n columns of a sixel, whose bits are the pixels from the top.
func (d *sixelDecoder) put(sixel, n int) {
	if !d.valid {
		d.valid = true
		d.fillBackground()
	}
	n = min(n, d.maxW-d.col)
	if n <= 0 {
		return
	}
	if sixel == 0 {
		d.col += n
		return
	}
	sixel &= 1<<max(min(6, d.maxH-d.row), 0) - 1
	if sixel != 0 {
		d.work += n
		d.w = max(d.w, d.col+n)
		d.h = max(d.h, d.row+bits.Len(uint(sixel)))
		if d.pix != nil {
			for b := 0; sixel>>b != 0; b++ {
				if sixel>>b&1 != 0 {
					off := (d.row+b)*d.stride + d.col*4
					fillRGBA(d.pix[off:off+n*4], d.palette[d.cur])
				}
			}
		}
	}
	d.col += n
}

// fillBackground fills the area the raster attributes declared with the first
// color register, unless the background is transparent.
func (d *sixelDecoder) fillBackground() {
	if d.transparent || d.pix == nil {
		return
	}
	for y := range d.h {
		fillRGBA(d.pix[y*d.stride:y*d.stride+d.w*4], d.palette[0])
	}
}

// fillRGBA sets all the pixels in p to c.
func fillRGBA(p []byte, c [4]byte) {
	if len(p) == 0 {
		return
	}
	copy(p, c[:])
	for n := 4; n < len(p); n *= 2 {
		copy(p[n:], p[:n])
	}
}

// decode decodes an image, as wide and high as its pixels, rounded up to
// whole cells of cw by ch pixels, with the rest transparent. It returns nil if
// there are no pixels, and with them the bottom of the last row followed by a
// graphic newline.
func (d *sixelDecoder) decode(data []byte, cw, ch int) (img *image.RGBA, bandBottom int) {
	d.pix = nil
	d.run(data)
	if !d.valid || d.w == 0 || d.h == 0 {
		return nil, 0
	}
	w, h := (d.w+cw-1)/cw*cw, (d.h+ch-1)/ch*ch
	img = image.NewRGBA(image.Rect(0, 0, w, h))
	d.pix, d.stride = img.Pix, img.Stride
	d.run(data)
	return img, d.bandBottom
}

// collectSixelData collects the data of a sixel image from the byte the parser
// got, which it handled with the action, from the start of the image to its
// end.
func (e *Emulator) collectSixelData(action parser.Action, b byte) {
	switch {
	case e.parser.State() != parser.DcsStringState:
		e.sixelData = nil
	case action == parser.StartAction:
		if e.parser.Command() == ansi.Command(0, 0, 'q') {
			e.sixelData = []byte{}
		}
	case action == parser.PutAction && e.sixelData != nil && len(e.sixelData) < sixelMaxData:
		e.sixelData = append(e.sixelData, b)
	}
}

// sixelCell returns the size of a cell in pixels for sixel images.
func (e *Emulator) sixelCell() (cw, ch int) {
	return min(max(e.cellWidth, 1), sixelMaxPixels), min(max(e.cellHeight, 1), sixelMaxPixels)
}

// handleSixel handles a sixel image, which is put at the cursor like xterm
// does: the screen scrolls with the image to get its last row to the bottom
// margin if needed, and the cursor ends up on that row, in the column the image
// started in. In display mode, the image goes to the top-left corner, and the
// cursor stays.
func (e *Emulator) handleSixel(params ansi.Params, data []byte) bool {
	bg, _, _ := params.Param(1, 0)
	s := e.scr
	cw, ch := e.sixelCell()
	scrolls := !e.isModeSet(sixelDisplayMode)
	pos := s.cur.Position
	cols, rows := max(sixelMaxPixels/cw, 1), max(sixelMaxPixels/ch, 1)
	if scrolls {
		cols = min(cols, s.Width()-pos.X)
	} else {
		pos = image.Point{}
		cols, rows = min(cols, s.Width()), min(rows, s.Height())
	}
	if cols <= 0 || rows <= 0 {
		return true
	}
	d := sixelDecoder{
		maxW:        cols * cw,
		maxH:        rows * ch,
		registers:   e.sixelColors(),
		transparent: bg == 1,
	}
	img, bandBottom := d.decode(data, cw, ch)
	if img == nil {
		return true
	}

	g := &s.gfx
	im := &kimage{img: img, size: len(img.Pix)}
	g.store(im)
	p := &placement{
		img:   im,
		src:   img.Rect,
		pos:   pos,
		cols:  img.Rect.Dx() / cw,
		rows:  img.Rect.Dy() / ch,
		cell:  image.Pt(cw, ch),
		sixel: true,
	}
	if scrolls {
		// xterm scrolls on every graphic newline to get the row under the
		// band into the region, and then to get the last row of the image
		// into it. The image is placed once the screen scrolled, as it moves
		// with the text, even when it does not fit in the region.
		x, last := pos.X, pos.Y+p.rows-1
		if x >= s.scroll.Max.X {
			x, last = s.scroll.Min.X, last+1
		}
		bottom := s.scroll.Max.Y - 1
		n := max(pos.Y+(bandBottom+ch-1)/ch-bottom, last-bottom, 0)
		e.scrollUp(n)
		e.setCursor(x, last-n)
		p.pos.Y -= n
	}
	g.addPlacement(p)
	return true
}

// sixelColors returns the number of color registers.
func (e *Emulator) sixelColors() int {
	if e.sixelRegisters == 0 {
		return sixelMaxRegisters
	}
	return e.sixelRegisters
}

// handleGraphicsAttributes replies to a query of the graphics attributes
// [XTSMGRAPHICS], which is about the color registers and the geometry of sixel
// graphics. It is a request without parameters to change anything but the
// number of color registers. Like in xterm without ReGIS, the item for it
// is invalid.
func (e *Emulator) handleGraphicsAttributes(params ansi.Params) bool {
	if len(params) != 3 {
		return false
	}
	item, _, _ := params.Param(0, 0)
	action, _, _ := params.Param(1, 0)
	value, _, _ := params.Param(2, 0)
	const (
		ok, badItem, badAction, failure = 0, 1, 2, 3
	)
	status, result, result2 := failure, 0, 0
	switch item {
	case 1:
		switch action {
		case 1:
			status, result = ok, e.sixelColors()
		case 2:
			e.sixelRegisters = 0
			status, result = ok, e.sixelColors()
		case 3:
			if value > 1 && value <= sixelMaxRegisters {
				e.sixelRegisters = value
				status, result = ok, value
			}
		case 4:
			status, result = ok, sixelMaxRegisters
		default:
			status = badAction
		}
	case 2:
		// Images take whole cells, as many as fit in the limit.
		cw, ch := e.sixelCell()
		switch action {
		case 1:
			status = ok
			result = min(e.Width(), sixelMaxPixels/cw) * cw
			result2 = min(e.Height(), sixelMaxPixels/ch) * ch
		case 4:
			status, result, result2 = ok, sixelMaxPixels/cw*cw, sixelMaxPixels/ch*ch
		case 2, 3:
		default:
			status = badAction
		}
	default:
		status = badItem
	}
	reply := fmt.Appendf(nil, "\x1b[?%d;%d", item, status)
	if status == ok {
		reply = fmt.Appendf(reply, ";%d", result)
		if item >= 2 {
			reply = fmt.Appendf(reply, ";%d", result2)
		}
	}
	_, _ = e.pw.Write(append(reply, 'S'))
	return true
}

// cutSixels removes the cells of area from the sixel images, which are not
// changed, as a host or a reader may have them: each image that is partly
// covered is replaced with the parts of it around the area. Other images are
// left alone.
func (s *Screen) cutSixels(area uv.Rectangle) {
	g := &s.gfx
	if g.sixels == 0 || area.Empty() {
		return
	}
	covered := func(p *placement) bool { return p.sixel && p.bounds().Overlaps(area) }
	if !slices.ContainsFunc(g.placements, covered) {
		return
	}
	screen := s.Bounds()
	var pieces []*placement
	for _, p := range g.placements {
		if !covered(p) {
			continue
		}
		b := p.bounds()
		cut := b.Intersect(area)
		for _, r := range [...]uv.Rectangle{
			{Min: b.Min, Max: image.Pt(b.Max.X, cut.Min.Y)},
			{Min: image.Pt(b.Min.X, cut.Max.Y), Max: b.Max},
			{Min: image.Pt(b.Min.X, cut.Min.Y), Max: image.Pt(cut.Min.X, cut.Max.Y)},
			{Min: image.Pt(cut.Max.X, cut.Min.Y), Max: image.Pt(b.Max.X, cut.Max.Y)},
		} {
			// Like the placements scrolled off the screen, the pieces off it
			// are dropped.
			if !r.Overlaps(screen) {
				continue
			}
			q := *p
			q.pos, q.cols, q.rows = r.Min, r.Dx(), r.Dy()
			off := r.Min.Sub(b.Min)
			q.src = image.Rect(0, 0, q.cols*p.cell.X, q.rows*p.cell.Y).Add(p.src.Min).Add(image.Pt(off.X*p.cell.X, off.Y*p.cell.Y))
			q.img.refs++
			pieces = append(pieces, &q)
		}
	}
	// The pieces hold their images before the covered placements are
	// removed, so that the images are kept.
	g.removePlacements(covered, false)
	g.placements = append(g.placements, pieces...)
	g.sixels += len(pieces)
	g.trimPlacements()
}
