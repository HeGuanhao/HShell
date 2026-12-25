package cvt

import (
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/exp/ordered"
)

// Screen represents a virtual terminal screen.
type Screen struct {
	// cb is the callbacks struct to use.
	cb *Callbacks
	// The buffer of the screen.
	buf *uv.RenderBuffer
	// The cur of the screen.
	cur   Cursor
	saved savedCursor
	// scroll is the scroll region.
	scroll uv.Rectangle
	// scrollback is the scrollback buffer for lines scrolled off the top.
	scrollback *Scrollback
	// rotate and rotateUsed are scratch space for moving lines.
	rotate     []uv.Line
	rotateUsed []int
	// reference makes the screen use the plain cell by cell implementations
	// instead of the fast paths, for tests to compare them.
	reference bool
	// used holds, for each line, a bound on the columns that can hold a
	// character: every cell at or past used[y] is [uv.EmptyCell]. Scrollback
	// and blanking lines use it to skip the empty cells instead of going
	// over the whole line, which for the short lines of most output is most
	// of the work. Every write marks the columns it may change, and anything
	// unusual marks the whole line.
	used []int
	// gfx holds the images of the screen.
	gfx graphics
	// kittyFlags and kittyStack are the kitty keyboard protocol flags in
	// effect and the flags saved by pushing, oldest first.
	kittyFlags int
	kittyStack []int
	// wrapped holds, for each line, whether it continues on the next one,
	// because writing went past its last column, and the semantic prompt
	// marks on it. Rewrapping the screen uses it to join the lines back.
	wrapped []wrapKind
}

// wrapKind holds what is known of a line. Its low bits tell whether the line
// continues on the next one, as one of the kinds below, and each of the bits
// above is a semantic prompt mark on the line. Everything that moves a line
// moves them with it.
type wrapKind uint8

const (
	noWrap wrapKind = iota
	// softWrap is a line that is full, and goes on in the next one.
	softWrap
	// wideWrap is a softWrap whose last cell is a blank that is not part of
	// the text, since the wide character that follows did not fit in it.
	wideWrap
)

// wrapMask selects the bits of a wrapKind that tell how the line wraps.
const wrapMask = 3

// wrap returns the part of k that tells how the line wraps.
func (k wrapKind) wrap() wrapKind { return k & wrapMask }

// marks returns the part of k that has the marks of the line.
func (k wrapKind) marks() wrapKind { return k &^ wrapMask }

// NewScreen creates a new screen.
func NewScreen(w, h int) *Screen {
	s := Screen{
		buf:        uv.NewRenderBuffer(w, h),
		scrollback: NewScrollback(DefaultScrollbackSize),
		saved:      noSavedCursor,
	}
	s.scroll = s.buf.Bounds()
	s.used = make([]int, h)
	s.wrapped = make([]wrapKind, h)
	return &s
}

// Reset resets the screen.
// It clears the screen, sets the cursor to the top left corner, reset the
// cursor styles, and resets the scroll region.
func (s *Screen) Reset() {
	s.buf.Clear()
	clear(s.used)
	clear(s.wrapped)
	s.scrollback.endLine()
	s.scrollback.setOffset(0)
	s.cur = Cursor{}
	s.saved = noSavedCursor
	s.resetMargins()
	s.gfx = graphics{}
	s.kittyFlags, s.kittyStack = 0, s.kittyStack[:0]
}

// resetMargins sets the scroll region to the whole screen.
func (s *Screen) resetMargins() {
	s.scroll = s.buf.Bounds()
}

// Bounds returns the bounds of the screen.
func (s *Screen) Bounds() uv.Rectangle {
	return s.buf.Bounds()
}

// Touched returns touched lines in the screen buffer.
func (s *Screen) Touched() []*uv.LineData {
	return s.buf.Touched
}

// ClearTouched clears the touched state.
func (s *Screen) ClearTouched() {
	s.buf.Touched = nil
}

// CellAt returns the cell at the given x, y position.
func (s *Screen) CellAt(x int, y int) *uv.Cell {
	return s.buf.CellAt(x, y)
}

// SetCell sets the cell at the given x, y position.
func (s *Screen) SetCell(x, y int, c *uv.Cell) {
	s.buf.SetCell(x, y, c)
	if c != nil {
		s.markUsed(y, x+max(c.Width, 1))
	}
}

// markUsed records that the cells of line y before column end may be
// written.
func (s *Screen) markUsed(y, end int) {
	if y >= 0 && y < len(s.used) {
		s.used[y] = max(s.used[y], end)
	}
}

// wrapLine records that line y goes on in the next one. A wide character that
// did not fit at column x leaves the cells of the line from there blank.
func (s *Screen) wrapLine(y, x int) {
	if y < 0 || y >= len(s.wrapped) {
		return
	}
	kind := softWrap
	if width := s.buf.Width(); x < width {
		s.FillArea(nil, uv.Rect(x, y, width-x, 1))
		kind = wideWrap
	}
	s.wrapped[y] = s.wrapped[y].marks() | kind
}

// markAllUsed records that every line may be written across its whole width.
func (s *Screen) markAllUsed() {
	for y := range s.used {
		s.used[y] = s.buf.Width()
	}
}

// Height returns the height of the screen.
func (s *Screen) Height() int {
	return s.buf.Height()
}

// Resize resizes the screen, keeping the lines as they are. See reflow for
// the main screen.
func (s *Screen) Resize(width int, height int) {
	if s.buf == nil {
		s.buf = uv.NewRenderBuffer(width, height)
	} else {
		s.buf.Resize(width, height)
		s.buf.Touched = nil
	}
	s.used = make([]int, s.buf.Height())
	s.markAllUsed()
	s.wrapped = make([]wrapKind, s.buf.Height())
	s.scroll = s.buf.Bounds()
	s.clampCursors()
	s.dropOffscreenPlacements()
}

// clampCursors moves the cursor and the saved cursor into the screen.
func (s *Screen) clampCursors() {
	for _, p := range []*uv.Position{&s.cur.Position, &s.saved.Position} {
		p.X = max(min(p.X, s.buf.Width()-1), 0)
		p.Y = max(min(p.Y, s.buf.Height()-1), 0)
	}
}

// reflow resizes the screen like [Screen.Resize], and rewraps its text.
//
// The lines the text wrapped into are joined back, in the screen and in the
// scrollback, and split again at the new width. Text that ends at the bottom
// of the screen stays there, with the lines that do not fit going to the
// scrollback and the lines it holds coming back as the screen gets taller.
// Text that ends above the bottom keeps its top, and the blank lines below it
// go first as the screen gets shorter. The cursor and the saved cursor stay at
// the same place in their line of text.
//
// A cursor that waits to wrap stays after the character it is on, and one that
// ends up after the last cell of its row waits to wrap on its last character.
// wrap tells whether the cursor waits to wrap, and reflow returns whether it
// does at the new size. The saved cursor keeps its own.
//
// The images move up or down as much as the line of the cursor does.
func (s *Screen) reflow(width, height int, wrap bool) bool {
	oldWidth, oldHeight := s.buf.Width(), s.buf.Height()
	if min(oldWidth, oldHeight, width, height) <= 0 {
		s.Resize(width, height)
		return false
	}
	oldY := s.cur.Y

	marks := [2]*uv.Position{&s.cur.Position, &s.saved.Position}
	pending := [2]bool{wrap, s.saved.atPhantom}
	for m, p := range marks {
		if c := s.CellAt(p.X, p.Y); pending[m] && c != nil {
			p.X += max(c.Width, 1)
		}
	}

	// length returns the cells of text of a row that has no wrapped line
	// going on in it. The row that a wrapped line goes on in keeps one.
	length := func(y int) int {
		n := textLen(s.buf.Lines[y], s.used[y])
		if n == 0 && y > 0 && s.wrapped[y-1].wrap() != noWrap {
			n = 1
		}
		return n
	}

	// The text ends at the cursor, or at the last line with anything on it.
	bottom := s.cur.Y
	for y := oldHeight - 1; y > s.cur.Y; y-- {
		if s.wrapped[y].wrap() != noWrap || length(y) > 0 {
			bottom = y
			break
		}
	}

	// The lines of the scrollback are rewrapped on their own, which leaves
	// the ones that the first line of the screen continues. They go with the
	// text of the screen, which is the part that has the cursors.
	sb := s.scrollback
	var text []uv.Line
	var textKinds []wrapKind
	if width != oldWidth {
		// HShell: avoid expanding an unbounded soft-wrapped line in one allocation.
		text, textKinds = sb.rewrap(width, height)
	}
	first := len(text)
	for y := 0; y <= bottom; y++ {
		line := s.buf.Lines[y]
		n := len(line)
		switch s.wrapped[y].wrap() {
		case noWrap:
			n = length(y)
		case softWrap:
			// The whole row is text.
		case wideWrap:
			if isBlank(&line[n-1]) {
				n--
			}
		}
		text = append(text, slices.Clone(line[:n]))
		textKinds = append(textKinds, s.wrapped[y])
	}

	// Join the lines of text, and split them in rows. The cursors are put
	// in the row and column that have the cell they were at.
	var (
		rows  []uv.Line
		kinds []wrapKind
		arena []uv.Cell
		row   = [2]int{-1, -1}
		col   [2]int
	)
	for a := 0; a < len(text); {
		b := a
		for b < len(text)-1 && textKinds[b].wrap() != noWrap {
			b++
		}

		at := [2]int{-1, -1} // The offset of the cursors in the line of text.
		for m, c := range marks {
			if i := first + c.Y; i >= a && i <= b {
				at[m] = c.X
				for _, l := range text[a:i] {
					at[m] += len(l)
				}
			}
		}
		// The cursor needs the cells up to it, which may end the row. The
		// saved cursor does not make the line longer.
		need := max(at[0], 0)
		start := len(rows)
		rows, kinds = appendRows(rows, kinds, &arena, text[a:b+1], textKinds[a:b+1], width, need)
		for m := range marks {
			if at[m] < 0 {
				continue
			}
			r := start
			for ; r < len(rows)-1 && at[m] >= len(rows[r]); r++ {
				at[m] -= len(rows[r])
			}
			row[m], col[m] = r, at[m]
		}
		a = b + 1
	}

	// The cursor stays on the screen. Text that ends above the bottom keeps
	// its top, so that a screen erased into the scrollback stays erased.
	kept := sb.Len()
	top := max(kept+len(rows)-height, 0)
	if bottom < oldHeight-1 {
		top = max(top, kept)
	}
	top = min(top, kept+row[0])
	for m, c := range marks {
		if row[m] >= 0 {
			c.X, c.Y = col[m], kept+row[m]-top
		}
	}
	shown, shownKinds := sb.pop(kept - top)
	for r := range top - kept {
		sb.adopt(rows[r], kinds[r])
	}
	shown = append(shown, rows[max(top-kept, 0):]...)
	shownKinds = append(shownKinds, kinds[max(top-kept, 0):]...)

	cells := make([]uv.Cell, width*height)
	s.buf.Lines = make([]uv.Line, height)
	s.used = make([]int, height)
	s.wrapped = make([]wrapKind, height)
	for y := range height {
		line := cells[y*width : (y+1)*width : (y+1)*width]
		if y < len(shown) {
			s.used[y] = copy(line, shown[y])
			s.wrapped[y] = shownKinds[y]
		}
		fillLine(line[s.used[y]:], uv.EmptyCell)
		s.buf.Lines[y] = line
	}
	s.buf.Touched = nil
	s.touchLines(0, height)
	s.scroll = s.buf.Bounds()
	for m, p := range marks {
		pending[m] = row[m] >= 0 && p.X == width
	}
	s.clampCursors()
	for m, p := range marks {
		// Stay on the last character, which may be a wide one.
		for pending[m] && p.X > 0 && s.buf.Lines[p.Y][p.X].Width == 0 {
			p.X--
		}
	}
	s.saved.atPhantom = pending[1]
	// ponytail: lines above the cursor that rewrap to another number of rows
	// leave their images off by the difference; map each placement like the
	// cursors if that shows.
	s.scrollPlacements(0, s.cur.Y-oldY)
	return pending[0]
}

// appendRows adds to rows and kinds the rows that the line of text made of the
// given rows takes at the given width, which has at least need cells. A line
// that is one row and fits is added as it is. The others are split in rows
// that are slices of the line, or of the cells that come from the arena when
// the rows of the line are joined. The marks of the rows of text, which have
// the given kinds, end up on the first row.
func appendRows(rows []uv.Line, kinds []wrapKind, arena *[]uv.Cell, text []uv.Line, textKinds []wrapKind, width, need int) ([]uv.Line, []wrapKind) {
	if len(text) == 1 && len(text[0]) <= width && need <= width {
		return append(rows, text[0]), append(kinds, textKinds[0].marks())
	}
	var marks wrapKind
	for _, k := range textKinds {
		marks |= k.marks()
	}

	// A line that is one row only needs to be split, which leaves its cells
	// where they are.
	joined := text[0]
	if len(text) > 1 || need > len(joined) {
		size := 0
		for _, l := range text {
			size += len(l)
		}
		joined = takeCells(arena, max(size, need))
		size = 0
		for _, l := range text {
			size += copy(joined[size:], l)
		}
		fillLine(joined[size:], uv.EmptyCell)
	}

	for start := 0; ; {
		end := min(start+width, len(joined))
		kind := softWrap
		// A wide character that does not fit goes to the next row.
		for end > start+1 && end < len(joined) && joined[end].Width == 0 {
			end--
			kind = wideWrap
		}
		if end == len(joined) {
			kind = noWrap
		}
		rows, kinds = append(rows, joined[start:end:end]), append(kinds, kind|marks)
		marks = 0
		if kind == noWrap {
			return rows, kinds
		}
		start = end
	}
}

// Width returns the width of the screen.
func (s *Screen) Width() int {
	return s.buf.Width()
}

// Clear clears the screen with blank cells. It also removes the images.
func (s *Screen) Clear() {
	s.gfx = graphics{}
	s.ClearArea(s.Bounds())
	s.clearMarks(0, s.buf.Height())
}

// clearMarks removes the marks from the lines in [top, bottom), which are
// blanked as a whole. Erasing part of a line leaves them, since shells draw
// their prompts again that way.
func (s *Screen) clearMarks(top, bottom int) {
	for y := top; y < min(bottom, len(s.wrapped)); y++ {
		s.wrapped[y] = s.wrapped[y].wrap()
	}
}

// ClearWithScrollback saves all non-empty lines to scrollback before clearing.
// This is used for operations like ED 2 (erase screen) where content should
// be preserved in history.
func (s *Screen) ClearWithScrollback() {
	if s.scrollback != nil {
		// Save all lines that have content before clearing
		for y := 0; y < s.buf.Height(); y++ {
			line := s.buf.Line(y)
			if line != nil && !s.isLineEmpty(line) {
				s.scrollback.pushRow(line, s.used[y], s.wrapped[y])
			} else {
				s.scrollback.endLine()
			}
		}
		s.scrollback.endLine()
	}
	s.Clear()
}

// isLineEmpty returns true if the line contains only empty/space cells.
func (s *Screen) isLineEmpty(line uv.Line) bool {
	for _, cell := range line {
		if cell.Content != "" && cell.Content != " " {
			return false
		}
	}
	return true
}

// ClearArea clears the given area.
func (s *Screen) ClearArea(area uv.Rectangle) {
	s.FillArea(nil, area)
}

// Fill fills the screen or part of it.
func (s *Screen) Fill(c *uv.Cell) {
	s.FillArea(c, s.Bounds())
}

// FillArea fills the given area with the given cell.
func (s *Screen) FillArea(c *uv.Cell, area uv.Rectangle) {
	// The buffer loops over the whole area, however far it reaches off screen.
	area = area.Intersect(s.buf.Bounds())
	if !s.reference && area.Min.X <= 0 && area.Max.X >= s.buf.Width() && (c == nil || c.Width <= 1) {
		s.fillLines(c, area)
	} else {
		s.buf.FillArea(c, area)
		for y := max(area.Min.Y, 0); y < min(area.Max.Y, s.buf.Height()); y++ {
			if c != nil && !isPlainEmpty(c) {
				s.markUsed(y, area.Max.X)
			}
			if area.Max.X >= s.buf.Width() {
				s.wrapped[y] = s.wrapped[y].marks()
			}
		}
	}
	s.touchArea(area)
}

// copyArea copies the cells of the src area to the position dst, where the
// two may overlap. A wide character cut by an edge of src is copied as a
// blank, and one cut by an edge of the destination is blanked.
func (s *Screen) copyArea(src uv.Rectangle, dst uv.Position) {
	// Copying out of a clone gets overlapping areas right.
	area := s.buf.CloneArea(src)
	for y, line := range area.Lines {
		for x := 0; x < len(line); x += max(line[x].Width, 1) {
			s.SetCell(dst.X+x, dst.Y+y, &line[x])
		}
	}
}

// fillLines fills whole lines at once, which needs none of the fixups for
// wide cells cut in half.
func (s *Screen) fillLines(c *uv.Cell, area uv.Rectangle) {
	fill := uv.EmptyCell
	if c != nil {
		fill = *c
	}
	used := s.buf.Width()
	if isPlainEmpty(&fill) {
		used = 0
	}
	for y := max(area.Min.Y, 0); y < min(area.Max.Y, s.buf.Height()); y++ {
		fillLine(s.buf.Lines[y], fill)
		s.used[y] = used
		s.wrapped[y] = s.wrapped[y].marks()
	}
}

// fillLine sets every cell of the line to c.
func fillLine(line uv.Line, c uv.Cell) {
	if len(line) == 0 {
		return
	}
	line[0] = c
	// Fill by doubling, which copies whole runs of cells at once.
	for filled := 1; filled < len(line); filled *= 2 {
		copy(line[filled:], line[:filled])
	}
}

// setHorizontalMargins sets the horizontal margins.
func (s *Screen) setHorizontalMargins(left, right int) {
	s.scroll.Min.X = left
	s.scroll.Max.X = right
}

// setVerticalMargins sets the vertical margins.
func (s *Screen) setVerticalMargins(top, bottom int) {
	s.scroll.Min.Y = top
	s.scroll.Max.Y = bottom
}

// setCursorX sets the cursor X position. If margins is true, the cursor is
// only set if it is within the scroll margins.
func (s *Screen) setCursorX(x int, margins bool) {
	s.setCursor(x, s.cur.Y, margins)
}

// setCursor sets the cursor position. If margins is true, the cursor is only
// set if it is within the scroll margins. This follows how [ansi.CUP] works.
func (s *Screen) setCursor(x, y int, margins bool) {
	old := s.cur.Position
	if !margins {
		y = ordered.Clamp(y, 0, s.buf.Height()-1)
		x = ordered.Clamp(x, 0, s.buf.Width()-1)
	} else {
		// Like xterm, a position left of or above the margins is only
		// bounded by the screen.
		y = ordered.Clamp(s.scroll.Min.Y+y, 0, s.scroll.Max.Y-1)
		x = ordered.Clamp(s.scroll.Min.X+x, 0, s.scroll.Max.X-1)
	}
	// A screen without cells has no position to clamp to.
	x, y = max(x, 0), max(y, 0)
	s.cur.X, s.cur.Y = x, y

	if s.cb.CursorPosition != nil && (old.X != x || old.Y != y) {
		s.cb.CursorPosition(old, uv.Pos(x, y))
	}
}

// moveCursor moves the cursor by the given x and y deltas. If the cursor
// position is inside the scroll region, it is bounded by the scroll region.
// Otherwise, it is bounded by the screen bounds.
// This follows how [ansi.CUU], [ansi.CUD], [ansi.CUF], [ansi.CUB], [ansi.CNL],
// [ansi.CPL].
func (s *Screen) moveCursor(dx, dy int) {
	scroll := s.scroll
	old := s.cur.Position
	if old.X < scroll.Min.X {
		scroll.Min.X = 0
	}
	if old.X >= scroll.Max.X {
		scroll.Max.X = s.buf.Width()
	}

	pt := uv.Pos(s.cur.X+dx, s.cur.Y+dy)

	var x, y int
	if old.In(scroll) {
		y = ordered.Clamp(pt.Y, scroll.Min.Y, scroll.Max.Y-1)
		x = ordered.Clamp(pt.X, scroll.Min.X, scroll.Max.X-1)
	} else {
		y = ordered.Clamp(pt.Y, 0, s.buf.Height()-1)
		x = ordered.Clamp(pt.X, 0, s.buf.Width()-1)
	}

	x, y = max(x, 0), max(y, 0)
	s.cur.X, s.cur.Y = x, y

	if s.cb.CursorPosition != nil && (old.X != x || old.Y != y) {
		s.cb.CursorPosition(old, uv.Pos(x, y))
	}
}

// Cursor returns the cursor.
func (s *Screen) Cursor() Cursor {
	return s.cur
}

// CursorPosition returns the cursor position.
func (s *Screen) CursorPosition() (x, y int) {
	return s.cur.X, s.cur.Y
}

// ScrollRegion returns the scroll region.
func (s *Screen) ScrollRegion() uv.Rectangle {
	return s.scroll
}

// SaveCursor saves the cursor position, pen and hyperlink.
func (s *Screen) SaveCursor() {
	s.saved.pen, s.saved.link, s.saved.Position = s.cur.Pen, s.cur.Link, s.cur.Position
}

// RestoreCursor restores the cursor position, pen and hyperlink saved by
// [Screen.SaveCursor]. The cursor is kept on the screen.
func (s *Screen) RestoreCursor() {
	s.cur.Pen, s.cur.Link = s.saved.pen, s.saved.link
	s.setCursor(s.saved.X, s.saved.Y, false)
}

// setCursorHidden sets the cursor hidden.
func (s *Screen) setCursorHidden(hidden bool) {
	changed := s.cur.Hidden != hidden
	s.cur.Hidden = hidden
	if changed && s.cb.CursorVisibility != nil {
		s.cb.CursorVisibility(!hidden)
	}
}

// setCursorStyle sets the cursor style.
func (s *Screen) setCursorStyle(style CursorStyle, blink bool) {
	changed := s.cur.Style != style || s.cur.Steady != !blink
	s.cur.Style = style
	s.cur.Steady = !blink
	if changed && s.cb.CursorStyle != nil {
		s.cb.CursorStyle(style, blink)
	}
}

// cursorPen returns the cursor pen.
func (s *Screen) cursorPen() uv.Style {
	return s.cur.Pen
}

// cursorLink returns the cursor link.
func (s *Screen) cursorLink() uv.Link {
	return s.cur.Link
}

// ShowCursor shows the cursor.
func (s *Screen) ShowCursor() {
	s.setCursorHidden(false)
}

// HideCursor hides the cursor.
func (s *Screen) HideCursor() {
	s.setCursorHidden(true)
}

// InsertCell inserts n blank characters at the cursor position pushing out
// cells to the right and out of the screen. This has no effect if the cursor
// is outside the left and right margins.
func (s *Screen) InsertCell(n int) {
	if n <= 0 {
		return
	}

	x, y := s.cur.X, s.cur.Y
	// The top and bottom margins don't apply.
	area := uv.Rect(s.scroll.Min.X, y, s.scroll.Dx(), 1)
	s.buf.InsertCellArea(x, y, n, s.blankCell(), area)
	s.markUsed(y, s.buf.Width())
}

// DeleteCell deletes n cells at the cursor position moving cells to the left.
// This has no effect if the cursor is outside the left and right margins.
func (s *Screen) DeleteCell(n int) {
	if n <= 0 {
		return
	}

	x, y := s.cur.X, s.cur.Y
	// The top and bottom margins don't apply.
	area := uv.Rect(s.scroll.Min.X, y, s.scroll.Dx(), 1)
	s.buf.DeleteCellArea(x, y, n, s.blankCell(), area)
	s.markUsed(y, s.buf.Width())
}

// shiftColumns shifts the columns of every line of the scroll region from
// column x to the right margin by n. If left is true it deletes the columns at
// x, filling the right margin with blank cells. Otherwise, it inserts blank
// columns at x, dropping the ones pushed past the right margin. This has no
// effect if the cursor is outside the scroll region.
func (s *Screen) shiftColumns(x, n int, left bool) {
	if n <= 0 || !s.cur.In(s.scroll) {
		return
	}

	blank := s.blankCell()
	for y := s.scroll.Min.Y; y < s.scroll.Max.Y; y++ {
		if left {
			s.buf.DeleteCellArea(x, y, n, blank, s.scroll)
		} else {
			s.buf.InsertCellArea(x, y, n, blank, s.scroll)
		}
		s.markUsed(y, s.buf.Width())
	}
	s.touchArea(uv.Rect(x, s.scroll.Min.Y, s.scroll.Max.X-x, s.scroll.Dy()))
}

// ScrollUp scrolls the content up n lines within the given region. Lines
// scrolled past the top margin are lost. This is equivalent to [ansi.SU] which
// moves the cursor to the top margin and performs a [ansi.DL] operation.
// Unlike them, it leaves the cursor where it is.
func (s *Screen) ScrollUp(n int) {
	s.deleteLines(s.scroll.Min.Y, n)
}

// ScrollDown scrolls the content down n lines within the given region. Lines
// scrolled past the bottom margin are lost. This is equivalent to [ansi.SD]
// which moves the cursor to top margin and performs a [ansi.IL] operation.
// Unlike them, it leaves the cursor where it is.
func (s *Screen) ScrollDown(n int) {
	s.insertLines(s.scroll.Min.Y, n)
}

// InsertLine inserts n blank lines at the cursor position Y coordinate.
// Only operates if cursor is within scroll region. Lines below cursor Y
// are moved down, with those past bottom margin being discarded.
// It returns true if the operation was successful.
func (s *Screen) InsertLine(n int) bool {
	if n <= 0 || !s.cur.In(s.scroll) {
		return false
	}

	s.insertLines(s.cur.Y, n)
	return true
}

// DeleteLine deletes n lines at the cursor position Y coordinate.
// Only operates if cursor is within scroll region. Lines below cursor Y
// are moved up, with blank lines inserted at the bottom of scroll region.
// If scrollback is enabled and cursor is at top of scroll region, lines
// are saved to the scrollback buffer before deletion.
// It returns true if the operation was successful.
func (s *Screen) DeleteLine(n int) bool {
	if n <= 0 || !s.cur.In(s.scroll) {
		return false
	}

	s.deleteLines(s.cur.Y, n)
	return true
}

// fullWidth reports whether the scroll region spans the whole width of the
// screen, so that scrolling it moves whole lines.
func (s *Screen) fullWidth() bool {
	return s.scroll.Min.X == 0 && s.scroll.Max.X == s.buf.Width()
}

// insertLines inserts n blank lines at line y of the scroll region, moving
// the lines below down and dropping the ones moved past the bottom margin.
func (s *Screen) insertLines(y, n int) {
	scroll := s.scroll
	if n <= 0 || y < scroll.Min.Y || y >= scroll.Max.Y {
		return
	}
	n = min(n, scroll.Max.Y-y)
	if len(s.gfx.placements) > 0 {
		s.scrollPlacements(y, n)
	}
	if s.fullWidth() {
		// The lines stay wrapped as they move down, and the new ones are not.
		w := s.wrapped[y:scroll.Max.Y]
		copy(w[n:], w)
		clear(w[:n])
	}
	if s.reference || !s.fullWidth() {
		s.buf.InsertLineArea(y, n, s.blankCell(), scroll)
		s.markAllUsed()
		return
	}

	// Move the lines that fall off the bottom to the top and blank them.
	s.rotateLines(y, scroll.Max.Y, scroll.Max.Y-y-n)
	for i := y; i < y+n; i++ {
		s.blankLine(i)
	}
	s.touchLines(y, scroll.Max.Y)
}

// deleteLines deletes n lines at line y of the scroll region, moving the
// lines below up and adding blank lines at the bottom margin. Lines deleted
// from the top of the screen, by a scroll region that spans the whole width,
// go to the scrollback buffer.
func (s *Screen) deleteLines(y, n int) {
	scroll := s.scroll
	if n <= 0 || y < scroll.Min.Y || y >= scroll.Max.Y {
		return
	}
	n = min(n, scroll.Max.Y-y)
	if len(s.gfx.placements) > 0 {
		s.scrollPlacements(y, -n)
	}
	fullWidth := s.fullWidth()

	// Save lines that will be deleted, since they would otherwise be lost
	// during scroll up operations.
	if fullWidth && s.scrollback != nil && y == 0 {
		for i := range n {
			s.scrollback.pushRow(s.buf.Lines[y+i], s.used[y+i], s.wrapped[y+i])
		}
	}
	if fullWidth {
		// The lines stay wrapped as they move up, and the new ones are not.
		w := s.wrapped[y:scroll.Max.Y]
		copy(w, w[n:])
		clear(w[len(w)-n:])
	}

	if s.reference || !fullWidth {
		s.buf.DeleteLineArea(y, n, s.blankCell(), scroll)
		s.markAllUsed()
		return
	}

	// Move the deleted lines to the bottom and blank them.
	s.rotateLines(y, scroll.Max.Y, n)
	for i := scroll.Max.Y - n; i < scroll.Max.Y; i++ {
		s.blankLine(i)
	}
	s.touchLines(y, scroll.Max.Y)
}

// rotateLines rotates the lines in [top, bottom) up by n lines, so the line
// at top+n ends up at top and the first n lines at the bottom. Moving the
// lines themselves is much cheaper than copying their cells.
func (s *Screen) rotateLines(top, bottom, n int) {
	lines := s.buf.Lines[top:bottom]
	if n <= 0 || n >= len(lines) {
		return
	}
	used := s.used[top:bottom]
	if n == 1 {
		first, firstUsed := lines[0], used[0]
		copy(lines, lines[1:])
		copy(used, used[1:])
		lines[len(lines)-1], used[len(used)-1] = first, firstUsed
		return
	}
	s.rotate = append(s.rotate[:0], lines[:n]...)
	copy(lines, lines[n:])
	copy(lines[len(lines)-n:], s.rotate)
	clear(s.rotate)

	s.rotateUsed = append(s.rotateUsed[:0], used[:n]...)
	copy(used, used[n:])
	copy(used[len(used)-n:], s.rotateUsed)
}

// blankLine fills line y with blank cells.
func (s *Screen) blankLine(y int) {
	line := s.buf.Lines[y]
	if c := s.blankCell(); c != nil {
		// Cells that take the background color aren't empty.
		fillLine(line, *c)
		s.used[y] = len(line)
		return
	}
	// Past the bound the line is empty already.
	end := min(s.used[y], len(line))
	for i := range line[:end] {
		line[i] = uv.EmptyCell
	}
	s.used[y] = 0
}

// isPlainEmpty reports whether the cell is [uv.EmptyCell].
func isPlainEmpty(c *uv.Cell) bool {
	return c.Content == " " && c.Width == 1 && isBlank(c)
}

// touchLines marks the lines in [top, bottom) as changed across the whole
// width. It does what calling TouchLine for each line does.
func (s *Screen) touchLines(top, bottom int) {
	b := s.buf
	width := b.Width()
	bottom = min(bottom, len(b.Lines))
	if len(b.Touched) < bottom {
		b.Touched = append(b.Touched, make([]*uv.LineData, bottom-len(b.Touched))...)
	}
	for y := max(top, 0); y < bottom; y++ {
		t := b.Touched[y]
		if t == nil {
			b.Touched[y] = &uv.LineData{FirstCell: 0, LastCell: width}
			continue
		}
		t.FirstCell = min(t.FirstCell, 0)
		t.LastCell = max(t.LastCell, width)
	}
}

// blankCell returns the cursor blank cell with the background color set to the
// current pen background color. If the pen background color is nil, the return
// value is nil.
func (s *Screen) blankCell() *uv.Cell {
	if s.cur.Pen.Bg == nil {
		return nil
	}

	c := uv.EmptyCell
	c.Style.Bg = s.cur.Pen.Bg
	return &c
}

// touchArea marks all lines in the given area as touched.
func (s *Screen) touchArea(area uv.Rectangle) {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		s.buf.TouchLine(area.Min.X, y, area.Max.X-area.Min.X)
	}
}

// Scrollback returns the screen's scrollback buffer.
func (s *Screen) Scrollback() *Scrollback {
	return s.scrollback
}

// SetScrollback sets the screen's scrollback buffer.
// Pass nil to disable scrollback.
func (s *Screen) SetScrollback(sb *Scrollback) {
	s.scrollback = sb
}

// SetScrollbackSize sets the maximum number of lines in the scrollback buffer.
func (s *Screen) SetScrollbackSize(maxLines int) {
	if s.scrollback == nil {
		s.scrollback = NewScrollback(maxLines)
	} else {
		s.scrollback.SetMaxLines(maxLines)
	}
}

// takeCells returns n blank cells from the arena, which gets a new block when
// it is short of them, so that many small lines come from few allocations.
func takeCells(arena *[]uv.Cell, n int) []uv.Cell {
	if n >= arenaBlock {
		return make([]uv.Cell, n)
	}
	if len(*arena) < n {
		*arena = make([]uv.Cell, arenaBlock)
	}
	cells := (*arena)[:n:n]
	*arena = (*arena)[n:]
	return cells
}

// arenaBlock is the number of cells of the blocks that takeCells allocates.
const arenaBlock = 1 << 14
