// HShell display access for CVT v1.1.0. See LICENSE and NOTICE.
package cvt

import uv "github.com/charmbracelet/ultraviolet"

// PaintView pins the choice of screen (including synchronized output) for
// one UI-thread paint. Nothing obtained from it may outlive the next Write,
// scroll, or Resize. It does not copy the viewport or own an SSH goroutine.
type PaintView struct {
	visible *Screen
	live    *Screen
	history *Scrollback
}

func (e *Emulator) PaintView() PaintView {
	return PaintView{e.view(), e.scr, e.Scrollback()}
}

// Held reports the temporary snapshot used by DEC synchronized output.
func (v PaintView) Held() bool { return v.visible != v.live }

// Row returns read-only cells, optionally using scratch for compact history.
// Negative y counts back from the most recent history entry. Reuse the same
// scratch for every row, without populating the random-access cell cache.
func (v PaintView) Row(y int, scratch uv.Line) (uv.Line, bool) {
	if y < 0 {
		s := v.history
		if s == nil || y < -s.Len() {
			return nil, false
		}
		i := (s.head + s.skip + s.Len() + y) % len(s.lines)
		return s.lines[i].decode(scratch), s.wrapped[i].wrap() != noWrap
	}
	if y >= v.visible.Height() {
		return nil, false
	}
	line := v.visible.buf.Line(y)
	kind := v.visible.wrapped[y].wrap()
	// The padding before a wide glyph is not part of the logical line.
	if kind == wideWrap && len(line) > 0 && isBlank(&line[len(line)-1]) {
		line = line[:len(line)-1]
	}
	return line, kind != noWrap
}
