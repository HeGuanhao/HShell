package cvt

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/ordered"
)

// attrUnderline stands for the underline style among the attribute bits of a
// cell, which has no bit of its own.
const attrUnderline = 1 << 8

// attrAll are the attributes that SGR 0 stands for in [ansi.DECCARA] and
// [ansi.DECRARA].
const attrAll = uv.AttrBold | attrUnderline | uv.AttrBlink | uv.AttrReverse | uv.AttrConceal

// rectBounds returns the area that rectangles are in: the screen, or the
// scroll region when origin mode is set.
func (e *Emulator) rectBounds() uv.Rectangle {
	if e.originMode {
		return e.scr.ScrollRegion()
	}
	return e.scr.Bounds()
}

// rectArea returns the rectangle given by the top, left, bottom and right
// parameters starting at params[i]. Missing and zero parameters default to
// the edges of the bounds, and the coordinates are relative to the bounds and
// clamped to them. The rectangle is empty when the top is below the bottom
// or the left is right of the right, and when the bounds are.
func (e *Emulator) rectArea(params ansi.Params, i int) uv.Rectangle {
	b := e.rectBounds()
	if b.Empty() {
		return uv.Rectangle{}
	}
	params = params[min(i, len(params)):]
	// coord returns the 1-based coordinate n, or def when it is not given.
	coord := func(n, def int) int {
		if v, _, _ := params.Param(n, 0); v > 0 {
			return v
		}
		return def
	}
	return uv.Rectangle{
		Min: uv.Pos(
			ordered.Clamp(b.Min.X+coord(1, 1)-1, b.Min.X, b.Max.X-1),
			ordered.Clamp(b.Min.Y+coord(0, 1)-1, b.Min.Y, b.Max.Y-1),
		),
		Max: uv.Pos(
			ordered.Clamp(b.Min.X+coord(3, b.Dx()), b.Min.X+1, b.Max.X),
			ordered.Clamp(b.Min.Y+coord(2, b.Dy()), b.Min.Y+1, b.Max.Y),
		),
	}
}

// copyRect copies a rectangle to another position, like [ansi.DECCRA]. Page
// numbers are ignored, and what doesn't fit at the destination is left out.
func (e *Emulator) copyRect(params ansi.Params) {
	src := e.rectArea(params, 0)
	if src.Empty() {
		return
	}
	dst := e.rectArea(params, 5).Min
	b := e.rectBounds()
	src.Max.X = min(src.Max.X, src.Min.X+b.Max.X-dst.X)
	src.Max.Y = min(src.Max.Y, src.Min.Y+b.Max.Y-dst.Y)
	e.scr.copyArea(src, dst)
}

// fillRect fills a rectangle with a character in the current pen, like
// [ansi.DECFRA]. A character that isn't in ASCII or Latin-1 is not accepted,
// and 0 is a space. Like in xterm, nothing is filled without parameters.
func (e *Emulator) fillRect(params ansi.Params) bool {
	if len(params) == 0 {
		return false
	}
	ch, _, _ := params.Param(0, 0)
	if ch == 0 {
		ch = ' '
	}
	if ch < ' ' || ch > 0xff || ch >= 0x7f && ch < 0xa0 {
		return false
	}
	area := e.rectArea(params, 1)
	e.scr.FillArea(&uv.Cell{
		Content: string(rune(ch)),
		Width:   1,
		Style:   e.scr.cursorPen(),
		Link:    e.scr.cursorLink(),
	}, area)
	e.scr.cutSixels(area)
	return true
}

// changeRectAttrs changes the attributes of the cells in a rectangle, or
// reverses them if reverse is set, like [ansi.DECCARA] and [ansi.DECRARA].
// With the extent selected by [ansi.DECSACE] being a stream, the cells run
// from the start of the rectangle to its end through whole lines. A wide
// character changes with its first cell.
func (e *Emulator) changeRectAttrs(params ansi.Params, reverse bool) {
	r := e.rectArea(params, 0)
	if r.Empty() {
		return
	}
	change := attrChange(params[min(4, len(params)):], reverse)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		x0, x1 := r.Min.X, r.Max.X
		if !e.rectExtent {
			if y > r.Min.Y {
				x0 = 0
			}
			if y < r.Max.Y-1 {
				x1 = e.scr.Width()
			}
		}
		line := e.scr.buf.Lines[y]
		for x := x0; x < x1; x++ {
			if line[x].Width > 0 {
				change(&line[x].Style)
			}
		}
		e.scr.markUsed(y, x1)
		e.scr.buf.TouchLine(x0, y, x1-x0)
	}
}

// attrChange returns a function that changes the attributes of a style as the
// SGR parameters of [ansi.DECCARA] say, or reverses them for the ones of
// [ansi.DECRARA] if reverse is set. Anything else in params is ignored.
func attrChange(params ansi.Params, reverse bool) func(*uv.Style) {
	var set, clr, tog uint16
	for _, p := range params {
		bit, on := uint16(0), true
		switch p.Param(-1) {
		case 0:
			bit, on = attrAll, reverse
		case 1:
			bit = uv.AttrBold
		case 4:
			bit = attrUnderline
		case 5:
			bit = uv.AttrBlink
		case 7:
			bit = uv.AttrReverse
		case 8:
			bit = uv.AttrConceal
		case 22:
			bit, on = uv.AttrBold, false
		case 24:
			bit, on = attrUnderline, false
		case 25:
			bit, on = uv.AttrBlink, false
		case 27:
			bit, on = uv.AttrReverse, false
		case 28:
			bit, on = uv.AttrConceal, false
		}
		switch {
		case reverse && on:
			tog ^= bit
		case on:
			set, clr = set|bit, clr&^bit
		case !reverse:
			set, clr = set&^bit, clr|bit
		}
	}
	return func(s *uv.Style) {
		// Like in xterm, rapid blinking is blinking.
		flags := uint16(s.Attrs)
		if flags&uv.AttrRapidBlink != 0 {
			flags = flags&^uv.AttrRapidBlink | uv.AttrBlink
		}
		if s.Underline != uv.UnderlineNone {
			flags |= attrUnderline
		}
		flags = (flags&^clr | set) ^ tog
		s.Attrs = uint8(flags & 0xff)
		switch {
		case flags&attrUnderline == 0:
			s.Underline = uv.UnderlineNone
		case s.Underline == uv.UnderlineNone:
			s.Underline = uv.UnderlineSingle
		}
	}
}
