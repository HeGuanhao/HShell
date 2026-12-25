// HShell changes to CVT v1.1.0. See LICENSE and NOTICE.
package cvt

import (
	"image/color"
	"reflect"
	"slices"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// The common plain ASCII row can be represented exactly by its bytes. Rich
// cells preserve exact ANSI colour types, zero-width columns and links.
type storedLine struct {
	raw    uv.Line
	runs   []styleRun
	shared bool
	text   string
	layout string // byte length and width for each non-ASCII row cell
	cost   int
}

type styleRun struct {
	start, end int
	style      uv.Style
	link       uv.Link
}

// Most coloured logs have a handful of attributes per line. Keep exact,
// comparable style values rather than reducing palette colours to RGB.
// Fall back to the original cells if runs would be larger or too numerous.
func storeLine(src uv.Line, reuse uv.Line, prev *storedLine) storedLine {
	if line, ok := compactLine(src, prev); ok {
		return line
	}
	if cap(reuse) < len(src) || cap(reuse) > 2*len(src) {
		reuse = slices.Clone(src)
	} else {
		reuse = reuse[:len(src)]
		copy(reuse, src)
		clear(reuse[len(src):cap(reuse)])
	}
	// Conservative accounting for amd64 cells plus string payloads.
	cost := 112 + cap(reuse)*112
	for i := range src {
		c := &src[i]
		cost += len(c.Content) + len(c.Link.Params) + len(c.Link.URL)
	}
	return storedLine{raw: reuse, cost: cost}
}

// Only the three interface fields can make a Style non-comparable.
// Checking the whole struct by reflection allocates per coloured run.
func comparableColor(c color.Color) bool {
	switch c.(type) {
	case nil, ansi.BasicColor, ansi.IndexedColor, ansi.TrueColor, ansi.RGBColor, color.RGBA, color.NRGBA:
		return true
	}
	return reflect.ValueOf(c).Comparable()
}

func compactLine(src uv.Line, prev *storedLine) (storedLine, bool) {
	var runs [16]styleRun
	n, size, links := 0, 0, 0
	ascii := true
	for i := range src {
		c := &src[i]
		if uint(c.Width) > 3 || len(c.Content) > 63 {
			return storedLine{}, false
		}
		size += len(c.Content)
		if c.Width != 1 || len(c.Content) != 1 {
			ascii = false
		}
		if n != 0 {
			last := &runs[n-1]
			if last.end == i && last.style == c.Style && last.link == c.Link {
				last.end++
				continue
			}
		}
		if c.Style.IsZero() && c.Link.IsZero() {
			continue
		}
		if n >= len(runs) || (n+1)*2 > len(src) || !comparableColor(c.Style.Fg) ||
			!comparableColor(c.Style.Bg) || !comparableColor(c.Style.UnderlineColor) {
			return storedLine{}, false
		}
		runs[n] = styleRun{i, i + 1, c.Style, c.Link}
		links += len(c.Link.URL) + len(c.Link.Params)
		n++
	}
	var b strings.Builder
	var layout string
	b.Grow(size)
	if ascii {
		for i := range src {
			b.WriteByte(src[i].Content[0])
		}
	} else {
		// Reuse immutable column widths and styles of consecutive log lines.
		// They are still charged in full to each row's byte budget.
		var v strings.Builder
		if prev != nil && len(prev.layout) == len(src) {
			layout = prev.layout
		} else {
			v.Grow(len(src))
		}
		for i := range src {
			c := &src[i]
			b.WriteString(c.Content)
			code := byte(c.Width<<6 | len(c.Content))
			if layout != "" {
				if code == layout[i] {
					continue
				}
				v.Grow(len(src))
				v.WriteString(layout[:i])
				layout = ""
			}
			v.WriteByte(code)
		}
		if layout == "" {
			layout = v.String()
		}
	}
	var styles []styleRun
	if n > 0 {
		if prev != nil && slices.Equal(prev.runs, runs[:n]) {
			styles = prev.runs
		} else {
			styles = slices.Clone(runs[:n])
		}
	}
	cost := 112 + size + len(layout) + cap(styles)*112 + links
	return storedLine{text: b.String(), layout: layout, runs: styles, cost: cost}, true
}

func (l storedLine) width() int {
	if l.layout != "" {
		return len(l.layout)
	}
	return len(l.text) + len(l.raw)
}
func (l storedLine) expand() uv.Line { return l.decode(nil) }
func (l storedLine) decode(scratch uv.Line) uv.Line {
	line := l.cells(scratch)
	for _, r := range l.runs {
		for i := r.start; i < r.end; i++ {
			line[i].Style, line[i].Link = r.style, r.link
		}
	}
	return line
}
func (l storedLine) cells(scratch uv.Line) uv.Line {
	if l.layout != "" {
		line := slices.Grow(scratch[:0], len(l.layout))[:len(l.layout)]
		start := 0
		for i := range line {
			end := start + int(l.layout[i]&63)
			line[i] = uv.Cell{Width: int(l.layout[i] >> 6), Content: l.text[start:end]}
			start = end
		}
		return line
	}
	if l.text == "" {
		return l.raw
	}
	line := slices.Grow(scratch[:0], len(l.text))[:len(l.text)]
	for i := range line {
		line[i] = uv.Cell{Width: 1, Content: l.text[i : i+1]}
	}
	return line
}

// Cache only one expanded row for column-at-a-time drawing/selection.
// The cache is immutable to allow concurrent readers of SafeEmulator.
type decodedRow struct {
	index int
	line  uv.Line
}

// SetByteBudget bounds retained history payloads, independent of the row
// limit. A zero limit disables the byte budget. New rows evict oldest first.
func (s *Scrollback) SetByteBudget(n int) {
	if s == nil {
		return
	}
	s.budget = max(0, n)
	s.trimBudget()
}

func (s *Scrollback) trimBudget() {
	for s.budget > 0 && s.bytes > s.budget && s.skip < len(s.lines) {
		i := (s.head + s.skip) % len(s.lines)
		s.bytes -= s.lines[i].cost
		s.lines[i] = storedLine{}
		s.skip++
		s.cache.Store(nil)
	}
	s.offset = min(s.offset, s.Len())
}

func (s *Scrollback) store(line uv.Line, kind wrapKind) {
	var reuse uv.Line
	if len(s.lines) == s.maxLines && !s.lines[s.head].shared {
		reuse = s.lines[s.head].raw
	}
	var prev *storedLine
	if s.Len() > 0 {
		i := s.head - 1
		if i < 0 {
			i = len(s.lines) - 1
		}
		prev = &s.lines[i]
	}
	s.keepLine(storeLine(line, reuse, prev), kind)
}
func (s *Scrollback) keepLine(item storedLine, kind wrapKind) {
	s.cache.Store(nil)
	if len(s.lines) < s.maxLines {
		s.lines = append(s.lines, item)
		s.wrapped = append(s.wrapped, kind)
		s.bytes += item.cost
	} else {
		i := s.head
		old := s.lines[i]
		s.lines[i], s.wrapped[i] = item, kind
		s.bytes += item.cost - old.cost
		s.head = (i + 1) % len(s.lines)
		if s.skip > 0 {
			s.skip--
		}
	}
	s.trimBudget()
}

func (s *Scrollback) recount() {
	s.bytes = 0
	for i := range s.lines {
		s.bytes += s.lines[i].cost
	}
	s.trimBudget()
}
