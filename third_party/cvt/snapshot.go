// HShell search snapshot for CVT v1.1.0. See LICENSE and NOTICE.
package cvt

import (
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
)

// Rows are immutable to readers. Compact rows share immutable strings, and
// shared rich rows are not recycled by the scrollback ring on the next push.
// Only the live screen is copied eagerly.
type SearchRows struct {
	rows  []storedLine
	wraps []bool
	start int
}

func (e *Emulator) SnapshotForSearch() *SearchRows {
	n := e.ScrollbackLen()
	if e.IsAltScreen() {
		n = 0
	}
	out := &SearchRows{rows: make([]storedLine, n+e.Height()), wraps: make([]bool, n+e.Height()), start: n}
	s := e.Scrollback()
	for i := range n {
		j := (s.head + s.skip + i) % len(s.lines)
		if len(s.lines[j].raw) > 0 {
			s.lines[j].shared = true
		}
		out.rows[i] = s.lines[j]
		out.wraps[i] = s.wrapped[j].wrap() != noWrap
	}
	view := e.PaintView()
	for y := range e.Height() {
		line, wrap := view.Row(y, nil)
		out.rows[n+y] = storedLine{raw: slices.Clone(line)}
		out.wraps[n+y] = wrap
	}
	return out
}

// Row is read-only. The result may use scratch until the next call.
func (s *SearchRows) Row(y int, scratch uv.Line) (uv.Line, bool) {
	i := s.start + y
	return s.rows[i].decode(scratch), s.wraps[i]
}

func (e *Emulator) ReadRow(y int) (uv.Line, bool) {
	line, kind := e.row(y)
	return line, kind != noWrap
}

// AddedRows also advances when a full ring replaces old rows.
func (e *Emulator) AddedRows() uint64 {
	if s := e.Scrollback(); s != nil {
		return s.added
	}
	return 0
}
