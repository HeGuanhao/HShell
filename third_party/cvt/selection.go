package cvt

import (
	uv "github.com/charmbracelet/ultraviolet"
)

// Text returns the text from start to end, both cells included, as a stream
// in reading order, like a selection made with a mouse. If end comes before
// start, they are swapped.
//
// A Y in [0, [Emulator.Height]) is a row of the screen, as in
// [Emulator.CellAt]. A negative Y is a line of the scrollback of the main
// screen: -1 is the newest line and -[Emulator.ScrollbackLen] the oldest. The
// scrollback can only be reached while the main screen is active, and on the
// alternate screen only the rows of the screen exist. Rows and columns that
// do not exist are clamped to the nearest one that does, and the cells that a
// short scrollback line is missing are blank.
//
// A row that wraps softly into the next one is joined to it. The other rows
// end with a newline, except the last one. The blank cells at the end of a row
// that does not wrap are not text and are dropped. A wide character is
// included when any of its cells is selected. It returns an empty string if
// nothing is selected.
func (e *Emulator) Text(start, end uv.Position) string {
	lo, hi, w := 0, e.Height()-1, e.Width()
	if !e.IsAltScreen() {
		lo = -e.ScrollbackLen()
	}
	if lo > hi || w <= 0 {
		return ""
	}
	start.Y, start.X = min(max(start.Y, lo), hi), min(max(start.X, 0), w-1)
	end.Y, end.X = min(max(end.Y, lo), hi), min(max(end.X, 0), w-1)
	if end.Y < start.Y || end.Y == start.Y && end.X < start.X {
		start, end = end, start
	}

	var b []byte
	for y := start.Y; y <= end.Y; y++ {
		line, kind := e.row(y)
		from, to := 0, w
		if y == start.Y {
			from = start.X
		}
		if y == end.Y {
			to = end.X + 1
		}
		if kind == noWrap {
			to = min(to, textLen(line, len(line)))
		}
		to = min(to, len(line))
		// A placeholder goes with the wide character before it.
		if from > 0 && from < to && line[from].Width == 0 && line[from-1].Width > 1 {
			from--
		}
		if from < to {
			b = appendText(b, line[from:to])
		}
		if kind == noWrap && y < end.Y {
			b = append(b, '\n')
		}
	}
	return string(b)
}

// row returns the cells of row y, a line of the scrollback when y is negative,
// and whether it continues on the next row. The blank cell that a wide
// character that did not fit left at the end of a screen row is left out.
func (e *Emulator) row(y int) (uv.Line, wrapKind) {
	if y < 0 {
		return e.scrs[0].scrollback.row(e.ScrollbackLen() + y)
	}
	line, kind := e.scr.buf.Line(y), e.scr.wrapped[y].wrap()
	if kind == wideWrap {
		line = line[:len(line)-1]
	}
	return line, kind
}

// appendText appends the text of the cells to b. A cell without content is a
// space, and the placeholder cells of a wide character add nothing.
func appendText(b []byte, cells uv.Line) []byte {
	for i := range cells {
		switch c := &cells[i]; {
		case c.Width == 0:
		case c.Content == "":
			b = append(b, ' ')
		default:
			b = append(b, c.Content...)
		}
	}
	return b
}
