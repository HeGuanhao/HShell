package main

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
)

const maxQuery = 128

type searchHit struct{ from, to uv.Position }

type terminalSearch struct {
	pending                        *searchCursor
	query                          string
	fuzzy                          bool
	needle                         []rune
	prefix                         []int
	marks                          []byte
	width, height, offset, visible int
	valid, chosen, held            bool
	current                        searchHit
	index, total                   int
}

func (s *terminalSearch) invalidate() {
	s.pending = nil
	s.valid = false
	s.total, s.index = 0, 0
	s.chosen = false
}

func (s *terminalSearch) set(q string, fuzzy bool) {
	*s = terminalSearch{query: q, fuzzy: fuzzy}
	if q == "" {
		return
	}
	s.needle = []rune(strings.ToLower(q))
	if len(s.needle) > maxQuery {
		s.needle = s.needle[:maxQuery]
	}
	p := make([]int, len(s.needle))
	for i, k := 1, 0; i < len(p); i++ {
		for k > 0 && s.needle[k] != s.needle[i] {
			k = p[k-1]
		}
		if s.needle[k] == s.needle[i] {
			k++
		}
		p[i] = k
	}
	s.prefix = p
}

// Only the viewport is scanned as the user types. A full scrollback scan is
// explicit (Enter or F3) and uses a bounded ring of cell positions instead of
// retaining a result object for every occurrence in a large stream of logs.
type searchCursor struct {
	positions [maxQuery]uv.Position
	k, head   int
}

func (t *sessionTab) scan(cur *searchCursor, view cvt.PaintView, scratch uv.Line, lo, hi int, visit func(searchHit)) {
	if t.term == nil || len(t.search.needle) == 0 {
		return
	}
	for y := lo; y <= hi; y++ {
		line, wrap := view.Row(y, scratch)
		cur.line(&t.search, t.term.Width(), y, line, wrap, visit)
	}
}

func (cur *searchCursor) line(s *terminalSearch, w, y int, line uv.Line, wrap bool, visit func(searchHit)) {
	q := s.needle
	positions := &cur.positions
	k, head := cur.k, cur.head
	// CVT omits the padding cell before a wide character that wrapped.
	if wrap {
		w = min(w, len(line))
	}
	for x := 0; x < w; {
		var cell *uv.Cell
		if x < len(line) {
			cell = &line[x]
		}
		width, content := 1, " "
		if cell != nil {
			width = max(cell.Width, 1)
			if cell.Style.Attrs&uv.AttrConceal != 0 {
				k = 0
				x += width
				continue
			}
			if cell.Width == 0 {
				x++
				continue
			}
			if cell.Content != "" {
				content = cell.Content
			}
		}
		for _, ch := range content {
			ch = unicode.ToLower(ch)
			if s.fuzzy {
				if q[k] != ch {
					if k == 1 && q[0] == ch {
						positions[0] = uv.Pos(x, y)
					}
					continue
				}
				head = k
			} else {
				for k > 0 && q[k] != ch {
					k = s.prefix[k-1]
				}
			}
			positions[head] = uv.Pos(x, y)
			head = (head + 1) % len(q)
			if q[k] == ch {
				k++
			}
			if k == len(q) {
				visit(searchHit{positions[head], uv.Pos(x+width-1, y)})
				k = 0
			}
		}
		x += width
	}

	// Preserve a partial match only across a soft wrap, including when
	// the next row is processed on a later window message.
	if !wrap {
		k = 0
	}
	cur.k, cur.head = k, head
}

func (t *sessionTab) visibleMatches(view cvt.PaintView, scratch uv.Line) []byte {
	e, s := t.term, &t.search
	if e == nil || len(s.needle) == 0 {
		return nil
	}
	w, h, off := e.Width(), e.Height(), e.ScrollOffset()
	if s.valid && s.held == view.Held() && s.width == w && s.height == h && s.offset == off {
		return s.marks
	}
	n := w * h
	if cap(s.marks) < n {
		s.marks = make([]byte, n)
	} else {
		s.marks = s.marks[:n]
		clear(s.marks)
	}
	s.width, s.height, s.offset, s.visible = w, h, off, 0
	s.valid, s.held = true, view.Held()
	lo, hi := -off, h-off-1
	extend := (len(s.needle)*2 + w - 1) / w
	oldest := -e.ScrollbackLen()
	if e.IsAltScreen() {
		oldest = 0
	}
	// The visitor reads the local ring directly. Passing its slice through an
	// arbitrary callback would move the ring to the heap on every repaint.
	var cur searchCursor
	t.scan(&cur, view, scratch, max(oldest, lo-extend), min(e.Height()-1, hi+extend), func(hit searchHit) {
		if hit.to.Y < lo || hit.from.Y > hi {
			return
		}
		s.visible++
		shade := byte(1)
		if s.chosen && hit == s.current {
			shade = 2
		}
		for _, pos := range cur.positions[:len(s.needle)] {
			if pos.Y >= lo && pos.Y <= hi {
				s.marks[(pos.Y+off)*w+pos.X] = shade
			}
		}
	})
	return s.marks
}

func (a *desktop) toggleFind(on bool) {
	t := a.active
	if t == nil || t.term == nil {
		return
	}
	if on {
		a.fileFocus = false
		if !t.finding {
			q := t.text()
			if len(q) > 512 || strings.ContainsAny(q, "\r\n") || len(utf16.Encode([]rune(q))) > maxQuery {
				q = ""
			}
			t.clearSelection()
			t.search.set(q, false)
			t.finding = true
			a.set("query", q)
		}
		a.focusNext = "query"
	} else {
		t.finding = false
		t.search = terminalSearch{}
		a.set("query", "")
		a.focus("terminal")
	}
	a.invalidate()
}

func before(a, b uv.Position) bool { return a.Y < b.Y || a.Y == b.Y && a.X < b.X }

func (a *desktop) find(step int) {
	t := a.active
	if t == nil || t.term == nil || !t.finding {
		return
	}
	e, s := t.term, &t.search
	if q := a.value("query"); q != s.query {
		s.set(q, s.fuzzy)
	}
	if len(s.needle) == 0 {
		return
	}
	top, bottom := -e.ScrollOffset(), e.Height()-1-e.ScrollOffset()
	from := -e.ScrollbackLen()
	if e.IsAltScreen() {
		from = 0
	}
	var first, last, next searchHit
	count, idx := 0, 0
	chosen, current := s.chosen, s.current
	added := e.AddedRows()
	visit := func(hit searchHit) {
		count++
		if count == 1 {
			first = hit
		}
		last = hit
		if step < 0 {
			if chosen && before(hit.from, current.from) || !chosen && hit.from.Y <= bottom {
				next, idx = hit, count
			}
		} else if idx == 0 && (chosen && before(current.from, hit.from) || !chosen && hit.to.Y >= top) {
			next, idx = hit, count
		}
	}
	cur := new(searchCursor)
	s.pending = cur
	done := func() {
		s.pending = nil
		if idx == 0 && count > 0 {
			if step < 0 {
				next, idx = last, count
			} else {
				next, idx = first, 1
			}
		}
		if idx != 0 && !e.IsAltScreen() {
			shift := int(e.AddedRows() - added)
			next.from.Y -= shift
			next.to.Y -= shift
			if next.from.Y < -e.ScrollbackLen() {
				s.invalidate()
				a.invalidate()
				return
			}
		}
		s.chosen, s.current, s.index, s.total, s.valid = idx > 0, next, idx, count, false
		if count == 0 {
			s.total = -1
		}
		if idx != 0 && (next.from.Y < top || next.to.Y > bottom) {
			e.SetScrollOffset(max(0, e.Height()/3-next.from.Y))
		}
		a.invalidate()
	}

	if (e.Height()-from)*e.Width() <= 60000 {
		var scratch uv.Line
		if from < 0 {
			scratch = make(uv.Line, e.Width())
		}
		t.scan(cur, e.PaintView(), scratch, from, e.Height()-1, visit)
		done()
		return
	}
	width, height := e.Width(), e.Height()
	snapshot := e.SnapshotForSearch()
	scratch := make(uv.Line, width)
	y := from
	var slice func()
	slice = func() {
		if a.active != t || !t.finding || s.pending != cur || t.term != e {
			return
		}
		deadline := time.Now().Add(2 * time.Millisecond)
		for y < height {
			line, wrap := snapshot.Row(y, scratch)
			cur.line(s, width, y, line, wrap, visit)
			y++
			if y%8 == 0 && time.Now().After(deadline) {
				a.yieldWork(slice)
				return
			}
		}
		done()
	}
	slice()
}

func (a *desktop) drawFind(r rect, p palette) {
	t, c := a.active, &a.c
	s := &t.search
	w := min(414, r.w-28)
	sr := rect{r.right() - w - 14, r.y + 8, w, 38}
	if a.tabMenu.target != nil && a.tabMenu.frame.right() > sr.x {
		sr.y += a.tabMenu.frame.h
	}
	// Keep the current result readable if it lies under the floating bar.
	if s.chosen && t.term != nil {
		cw, ch := a.cellSize()
		if s.current.to.Y+t.term.ScrollOffset() <= 2 && r.x+14+a.gutter()+(s.current.to.X+1)*cw >= sr.x && r.h > ch*6+58 {
			sr.y = r.bottom() - 88
		}
	}
	c.box(sr, p.bar, p.edge, 6)
	a.area("find-box", sr, "输入即高亮本屏匹配，Enter 搜索全部滚动历史", func() { a.focus("query") })
	x := sr.right() - 88
	a.field("query", rect{sr.x + 11, sr.y + 9, w - 245, 20}, s.query, "搜索终端内容", p.fg, p.bar, normal, 13, false)
	status := ""
	if s.query != "" {
		switch {
		case s.pending != nil:
			status = "查找中…"
		case s.chosen && s.total > 0:
			status = fmt.Sprintf("%d/%d", s.index, s.total)
		case s.valid && s.total < 0:
			status = "无匹配"
		default:
			status = fmt.Sprintf("本屏 %d", s.visible)
		}
	}
	c.text(rect{x - 145, sr.y, 91, 38}, status, 12, normal, p.sub, center)
	mode := rect{x - 52, sr.y + 6, 46, 26}
	tint := p.sub
	if s.fuzzy {
		c.box(mode, blue, blue, 5)
		tint = white
	} else if a.hot == "fuzzy" {
		c.box(mode, p.edge, p.edge, 5)
	}
	c.text(mode, "模糊", 12, normal, tint, center)
	a.area("fuzzy", mode, "模糊查找 · 按顺序匹配不连续的字符", func() {
		s.set(a.value("query"), !s.fuzzy)
		a.focusNext = "query"
		a.invalidate()
	})
	a.tool("prev-result", rect{x, sr.y + 5, 27, 27}, "ArrowUp", "上一处 · Shift+Enter / Shift+F3", p.sub, func() { a.find(-1) })
	a.tool("next-result", rect{x + 27, sr.y + 5, 27, 27}, "ArrowDown", "下一处 · Enter / F3", p.sub, func() { a.find(1) })
	a.tool("quit-find", rect{x + 54, sr.y + 5, 27, 27}, "X", "关闭查找 · Esc", p.sub, func() { a.toggleFind(false) })
}
