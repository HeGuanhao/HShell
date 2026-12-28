package main

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

type palette struct {
	bg, fg, bar, sub, edge, cursor, sel ink
	name                                string
	light                               bool
	tints                               *[roleCount]ink
}

var schemes = []palette{
	{navy, 0xe0eaf6, darkBar, soft, 0x2c4663, 0x78e2c4, 0x355b82, "深海蓝", false, &oceanRoles},
	{0x16191f, 0xe0e7f1, 0x0f1217, 0xbec6d4, 0x374150, 0x86e5bd, 0x44505e, "石墨黑", false, &graphiteRoles},
	{0xfafbfe, 0x172943, 0xe9eff5, 0x3e5773, 0xc8d3e3, 0x2768cf, 0xb9d7ff, "浅色", true, &dayRoles},
	{0x102722, 0xdcefe4, 0x0b1d19, 0xb3d1c4, 0x305149, 0x7ce8bc, 0x305c50, "松林绿", false, &pineRoles},
	{0x211d32, 0xeee9ff, 0x191527, 0xc6bedf, 0x48415f, 0xe3b3ff, 0x514274, "暮光紫", false, &twilightRoles},
	{0x050608, 0xf7f9ff, 0x101114, 0xc6cedc, 0x383d48, 0xffdc71, 0x34476a, "曜石黑", false, &blackRoles},
	{0xfff6e5, 0x392f24, 0xf4e9d4, 0x6f5d4c, 0xe1d0b4, 0x9b5017, 0xf5d599, "暖纸", true, &paperRoles},
	{0xeaf6f1, 0x17392e, 0xddeee8, 0x416759, 0xb9d6ca, 0x006858, 0xa8dfcd, "薄荷", true, &mintRoles},
	{0xf7edc8, 0x362f20, 0xede1b8, 0x635435, 0xcabc8f, 0x85500d, 0xe3c579, "米黄纸", true, &riceRoles},
}
var ansiColors = [16]ink{0x34475e, 0xff7e85, 0x6ce1b4, 0xf8d580, 0x71b4ff, 0xcba0ff, 0x66d8ed, 0xd7e4f4, 0x758ba4, 0xff979c, 0x93f3c6, 0xffe797, 0x97ccff, 0xe2baff, 0x9aeeff, 0xffffff}
var lightANSI = [16]ink{0x223044, 0xb42338, 0x047a48, 0x9d5f0a, 0x175dc5, 0x874199, 0x10768b, 0xc6ccd8, 0x52617d, 0xcc333b, 0x008956, 0x8d6b13, 0x176cbe, 0xa54cb5, 0x087e9a, 0xeeeeee}

func termInk(c color.Color, fallback ink, light bool) ink {
	if c == nil {
		return fallback
	}
	index := 256
	switch value := c.(type) {
	case ansi.BasicColor:
		index = int(value)
	case ansi.IndexedColor:
		index = int(value)
	}
	if index < 16 {
		if light {
			return lightANSI[index]
		}
		return ansiColors[index]
	}
	r, g, b, _ := c.RGBA()
	return ink((r>>8)<<16 | (g>>8)<<8 | (b >> 8))
}

func (a *desktop) cellSize() (int, int) { return a.prefs.cellSize() }
func (a *desktop) gutter() int {
	if !a.prefs.LineNumbers {
		return 0
	}
	cw, _ := a.cellSize()
	return 4*cw + 16
}
func (a *desktop) toggleNumbers() {
	a.prefs.LineNumbers = !a.prefs.LineNumbers
	a.prefsChanged()
	a.resizeTerminal()
}
func (a *desktop) cellCount() (int, int) {
	return a.rowsCols(a.loc.term)
}
func (a *desktop) rowsCols(r rect) (int, int) {
	if r.w == 0 {
		return 120, 24
	}
	w, h := a.cellSize()
	return clamp((r.w-28-a.gutter())/w, 12, 600), clamp((r.h-58)/h, 2, 250)
}
func (a *desktop) resizeTerminal() {
	if len(a.views) > 0 {
		for _, v := range a.views {
			a.resizeOne(v.tab, v.content)
		}
		return
	}
	a.resizeOne(a.active, a.loc.term)
}
func (a *desktop) resizeOne(t *sessionTab, r rect) {
	if t == nil || t.term == nil || a.hidden {
		return
	}
	cols, rows := a.rowsCols(r)
	if t.term.Width() != cols || t.term.Height() != rows {
		t.clearSelection()
		t.term.Resize(cols, rows)
		t.invalidateColors()
		t.search.invalidate()
		a.invalidate()
	}
	a.sendSize(t)
}

// Keep at most one resize request per tab on the wire. If the user drags
// again during a slow network write, send only the most recent dimensions.
func (a *desktop) sendSize(t *sessionTab) {
	if !t.online() || t.term == nil || t.resizing {
		return
	}
	cols, rows := t.term.Width(), t.term.Height()
	if t.lastCols == cols && t.lastRows == rows {
		return
	}
	t.resizing = true
	go func() {
		err := a.remote.Resize(t.id, cols, rows)
		a.post(func() {
			t.resizing = false
			if !t.online() {
				return
			}
			if err != nil {
				a.warn(err)
				return
			}
			t.lastCols, t.lastRows = cols, rows
			a.sendSize(t)
		})
	}()
}

func (t *sessionTab) cell(x, y int) *uv.Cell {
	if t.term == nil || x < 0 || x >= t.term.Width() || y >= t.term.Height() {
		return nil
	}
	if y < 0 {
		i := y + t.term.ScrollbackLen()
		if i < 0 {
			return nil
		}
		return t.term.ScrollbackCellAt(x, i)
	}
	return t.term.CellAt(x, y)
}
func (t *sessionTab) selected(x, y int) bool {
	if !t.selection {
		return false
	}
	s, e := t.start, t.end
	if t.block {
		return x >= min(s.X, e.X) && x <= max(s.X, e.X) && y >= min(s.Y, e.Y) && y <= max(s.Y, e.Y)
	}
	if s.Y > e.Y || s.Y == e.Y && s.X > e.X {
		s, e = e, s
	}
	return (y > s.Y || y == s.Y && x >= s.X) && (y < e.Y || y == e.Y && x <= e.X)
}
func (a *desktop) hitCell(x, y int) uv.Position {
	w, h := a.cellSize()
	e := a.active.term
	return uv.Pos(clamp((x-a.loc.term.x-14-a.gutter())/w, 0, e.Width()-1), clamp((y-a.loc.term.y-10)/h, 0, e.Height()-1)-e.ScrollOffset())
}
func (t *sessionTab) word(pos uv.Position) {
	// IP addresses and file paths are useful copy targets, so keep dots, dashes
	// and slashes. Delimiters and whitespace still separate words.
	class := func(x int) int {
		c := t.cell(x, pos.Y)
		if c == nil {
			return 0
		}
		if c.Width == 0 && x > 0 {
			c = t.cell(x-1, pos.Y)
		}
		if c == nil || c.Content == "" {
			return 0
		}
		r, _ := utf8.DecodeRuneInString(c.Content)
		if unicode.IsSpace(r) {
			return 0
		}
		if strings.ContainsRune("(){}[]<>:;=|\\\"'\x60,，。；：、!?", r) {
			return 1
		}
		return 2
	}
	kind := class(pos.X)
	lo, hi := pos.X, pos.X
	if kind == 2 {
		for lo > 0 && class(lo-1) == kind {
			lo--
		}
		for hi+1 < t.term.Width() && class(hi+1) == kind {
			hi++
		}
	}
	t.selection = kind != 0
	t.start = uv.Pos(lo, pos.Y)
	t.end = uv.Pos(hi, pos.Y)
}
func (a *desktop) terminalCopy() {
	if a.active == nil {
		return
	}
	a.copy(a.active.text())
}
func (a *desktop) paste() {
	t := a.active
	if !t.online() {
		return
	}
	s, e := clip.get(a.hwnd)
	if e != nil {
		a.warn(e)
		return
	}
	a.pasteText(s)
}

type runStyle struct {
	fg, bg ink
	style  int
}

func (a *desktop) drawCells(t *sessionTab, p palette, r rect) {
	a.drawGrid(t, p, r, a.prefs.appearance, &a.c.live, a.gutter())
}

func (a *desktop) drawGrid(t *sessionTab, p palette, r rect, look appearance, fonts *gridFonts, gutter int) {
	e, c := t.term, &a.c
	if e == nil {
		return
	}
	cw, ch := look.cellSize()
	x0, y0 := r.x+14+gutter, r.y+10
	pos := e.CursorPosition()
	offset := e.ScrollOffset()
	view := e.PaintView()
	var scratch uv.Line
	if offset > 0 || t.finding && e.ScrollbackLen() > 0 {
		if len(c.historyRow) < e.Width() {
			c.historyRow = make(uv.Line, e.Width())
		}
		scratch = c.historyRow
		defer clear(scratch)
	}
	keymarks := t.highlight(view, scratch)
	colors := t.colorMarks(look, view, scratch)
	roles := p.tints
	var highlights []byte
	if t.finding {
		highlights = t.visibleMatches(view, scratch)
	}
	showCursor := t == a.active && offset == 0 && t.online() && !e.CursorHidden() && a.modal == nil
	if gutter > 0 {
		g := gutter
		c.fill(rect{r.x, r.y, g + 4, r.h - 45}, p.bar)
		c.fill(rect{r.x + g + 3, r.y + 5, 1, r.h - 54}, p.edge)
		base := e.ScrollbackLen() - offset
		if e.IsAltScreen() {
			base = 0
		}
		for row := 0; row < min(e.Height(), (r.h-50)/ch); row++ {
			fg := p.sub
			if showCursor && row == pos.Y {
				fg = p.cursor
			}
			c.text(rect{r.x + 4, y0 + row*ch, g - 10, ch}, strconv.Itoa(base+row+1), max(10, a.prefs.Font-2), mono, fg, right)
		}
	}
	clip := c.clip(rect{x0, y0, r.right() - x0 - 7, r.h - 55})
	// SaveDC must own the font before batching selections.
	if clip == 0 {
		return
	}
	defer c.restore(clip)
	// Position each glyph at its cell boundary. GetTextExtent alone drifts
	// across mixed narrow/CJK runs, especially at fractional DPI settings.
	var chars [1536]uint16
	var advances [1536]int32
	// RestoreDC restores the original selections once per pane. Avoid reselecting
	// the same font and allocating a LazyProc argument slice for each token.
	var selected win.HFONT
	lastColor := ink(0xffffffff)
	extTextOut := extText.Addr()
	limitW, limitH := min(e.Width(), (r.w-10)/cw), min(e.Height(), (r.h-40)/ch)
	var style runStyle
	for row := 0; row < limitH; row++ {
		y := y0 + row*ch
		cells, _ := view.Row(row-offset, scratch)
		start, count := 0, 0
		flush := func(end int) {
			if end <= start {
				return
			}
			line := rect{x0 + start*cw, y, (end - start) * cw, ch}
			if style.bg != p.bg {
				c.fill(line, style.bg)
			}
			if count == 0 {
				return
			}
			font := fonts.get(c, style.style)
			if selected != font.handle {
				win.SelectObject(c.dc, win.HGDIOBJ(font.handle))
				selected = font.handle
			}
			if lastColor != style.fg {
				win.SetTextColor(c.dc, bgr(style.fg))
				lastColor = style.fg
			}
			top := c.px(y + 2)
			if style.style&mono == 0 {
				top = c.px(y)
			}
			if look.Face != 0 || look.Spacing != 0 {
				top = c.px(y) + (c.px(y+ch)-c.px(y)-font.height)/2
			}
			syscall.SyscallN(extTextOut, uintptr(c.dc), uintptr(c.px(line.x)), uintptr(top), 0, 0, uintptr(unsafe.Pointer(&chars[0])), uintptr(count), uintptr(unsafe.Pointer(&advances[0])))
			count = 0
		}
		for col := 0; col < limitW; {
			var cell *uv.Cell
			if col < len(cells) {
				cell = &cells[col]
			}
			width := 1
			content := " "
			s := runStyle{p.fg, p.bg, mono}
			if cell != nil {
				width = max(1, cell.Width)
				if cell.Content != "" {
					content = cell.Content
				}
				st := cell.Style
				s.fg = termInk(st.Fg, p.fg, p.light)
				s.bg = termInk(st.Bg, p.bg, p.light)
				if len(colors) > 0 && st.Fg == nil && st.Bg == nil && st.Attrs&(uv.AttrReverse|uv.AttrConceal) == 0 {
					if role := colors[row*e.Width()+col]; role != plainText {
						s.fg = roles[role]
					}
				}
				if st.Attrs&uv.AttrReverse != 0 {
					s.fg, s.bg = s.bg, s.fg
				}
				if st.Attrs&uv.AttrConceal != 0 {
					s.fg = s.bg
				}
				if width > 1 {
					s.style = normal
				}
				if st.Attrs&uv.AttrBold != 0 {
					s.style |= bold
				}
				if st.Attrs&uv.AttrItalic != 0 {
					s.style |= italic
				}
				if st.Attrs&uv.AttrStrikethrough != 0 {
					s.style |= strike
				}
				if st.Underline != uv.UnderlineNone {
					s.style |= underline
				}
			}
			if len(keymarks) > 0 {
				switch keymarks[row*e.Width()+col] {
				case 1:
					s.fg, s.bg = 0x461b21, 0xffada8
				case 2:
					s.fg, s.bg = 0x312707, 0xffde77
				case 3:
					s.fg, s.bg = 0x082f2d, 0x7fe0ce
				}
			}
			if len(highlights) > 0 {
				switch highlights[row*e.Width()+col] {
				case 1:
					s.bg, s.fg = 0xffdf80, 0x202338
				case 2:
					s.bg, s.fg = 0xff954f, 0x241b1b
				}
			}
			if t.selected(col, row-offset) || width == 2 && t.selected(col+1, row-offset) {
				s.bg = p.sel
				s.fg = p.fg
			}
			if showCursor && pos.X == col && pos.Y == row {
				s.bg = p.cursor
				s.fg = p.bg
			}
			if cell != nil && cell.Style.Attrs&uv.AttrConceal != 0 {
				s.fg = s.bg
			}
			if col == 0 {
				style = s
			}
			if s != style || count+32 >= len(chars) {
				flush(col)
				style = s
				start = col
			}
			delta := c.px(x0+(col+width)*cw) - c.px(x0+col*cw)
			if content == " " && s.bg == p.bg && s.style&underline == 0 && count == 0 {
				start = col + width
				col += width
				continue
			}
			begin := count
			for _, r := range content {
				if count-begin >= 28 {
					break
				}
				if r > 0xffff {
					l, h := utf16.EncodeRune(r)
					chars[count], chars[count+1] = uint16(l), uint16(h)
					advances[count], advances[count+1] = 0, 0
					count += 2
				} else {
					chars[count] = uint16(r)
					advances[count] = 0
					count++
				}
			}
			if count > begin {
				advances[count-1] = delta
			}
			col += width
		}
		flush(limitW)
	}
}

func (a *desktop) drawOutput(r rect, p palette) {
	t, c := a.active, &a.c
	a.drawCells(t, p, r)
	a.loc.scroll = rect{}
	e := t.term
	if e == nil || e.IsAltScreen() || e.ScrollbackLen() == 0 {
		return
	}
	track := rect{r.right() - 8, r.y + 8, 5, r.h - 62}
	h := max(22, track.h*e.Height()/(e.Height()+e.ScrollbackLen()))
	thumb := rect{track.x, track.y + (track.h-h)*(e.ScrollbackLen()-e.ScrollOffset())/e.ScrollbackLen(), 5, h}
	c.box(thumb, dim, dim, 2)
	a.loc.scroll = track.grow(3)
}

func (a *desktop) drawTerminal(r rect) {
	t, c := a.active, &a.c
	p := schemes[a.prefs.Theme]
	c.fill(r, p.bg)
	if t.state == "opening" {
		c.text(r, "正在连接 "+login(t.p)+"…", 14, normal, p.sub, center)
		a.button("cancel-connection", rect{r.x + r.w/2 - 53, r.y + r.h/2 + 28, 106, 32}, "取消连接", "", false, func() { a.closeTab(t, false) })
		return
	}
	a.drawOutput(r, p)
	a.drawCommandBar(r)
}
func (a *desktop) drawCommandBar(r rect) {
	t, c, p := a.active, &a.c, schemes[a.prefs.Theme]
	if t.state == "opening" {
		a.button("cancel-connection", rect{r.x + r.w/2 - 53, r.bottom() - 40, 106, 32}, "取消连接", "", false, func() { a.closeTab(t, false) })
		return
	}
	box := rect{r.x + 12, r.bottom() - 43, r.w - 24, 34}
	a.loc.command = box
	c.box(box, p.bar, p.edge, 6)
	accent := sky
	if p.light {
		accent = p.cursor
	}
	if t.state == "closed" {
		c.symbol(rect{box.x + 10, box.y + 9, 16, 16}, "Unplug", red)
		c.text(rect{box.x + 35, box.y, box.w - 235, 34}, t.msg, 12, normal, p.sub, left)
		a.link("edit-session", rect{box.right() - 198, box.y + 2, 91, 30}, "编辑连接", "SquarePen", accent, func() { a.reconnect(t, true) })
		a.button("retry", rect{box.right() - 104, box.y + 3, 99, 28}, "重新连接", "PlugZap", true, func() { a.reconnect(t, false) })
	} else {
		c.symbol(rect{box.x + 10, box.y + 9, 17, 17}, "Terminal", accent)
		x := box.right() - 8
		for _, v := range []struct {
			icon, tip string
			click     func()
		}{
			{"Unplug", "断开连接", func() { a.requestTabAction(t, disconnectTab) }},
			{"Brush", "清除滚动历史", a.clearScrollback},
			{"ClipboardPaste", "粘贴剪贴板 · Ctrl+V", a.paste}, {"Copy", "拖选复制 · 双击选词 · 三击选行", a.terminalCopy},
			{"Search", "查找 · Ctrl+Shift+F", func() { a.toggleFind(!t.finding) }},
		} {
			x -= 27
			a.tool("term-"+v.icon, rect{x, box.y + 4, 26, 26}, v.icon, v.tip, p.sub, v.click)
		}
		x -= 75
		c.text(rect{x, box.y, 70, 34}, fmt.Sprintf("%d × %d", t.term.Width(), t.term.Height()), 12, mono, p.sub, center)
		x -= 27
		a.tool("send", rect{x, box.y + 4, 26, 26}, "CornerDownLeft", "发送命令 · Enter", accent, a.sendCommand)
		fieldHeight := 19
		if a.prefs.Face != 0 || a.prefs.Weight != 0 {
			fieldHeight = clamp(c.logical(c.live.get(c, commandFont).height)+2, 19, 30)
		}
		a.field("command", rect{box.x + 35, box.y + (box.h-fieldHeight+1)/2, x - box.x - 39, fieldHeight}, t.draft, "输入命令，Enter 发送，↑ ↓ 查看历史，Esc 返回终端", p.fg, p.bar, mono, 14, false)
	}
	if t.finding {
		if a.loc.term.w >= 345 {
			r = a.loc.term
		}
		a.drawFind(r, p)
	}
}
func (a *desktop) positionIME() {
	if !a.active.online() || a.modal != nil {
		return
	}
	e := a.active.term
	pos := e.CursorPosition()
	w, h := a.cellSize()
	x, y := a.loc.term.x+14+a.gutter()+pos.X*w, a.loc.term.y+10+pos.Y*h
	imm := windows.NewLazySystemDLL("imm32.dll")
	ctx, _, _ := imm.NewProc("ImmGetContext").Call(uintptr(a.hwnd))
	if ctx == 0 {
		return
	}
	defer imm.NewProc("ImmReleaseContext").Call(uintptr(a.hwnd), ctx)
	form := struct {
		Style uint32
		Pos   win.POINT
		Area  win.RECT
	}{Style: 2, Pos: win.POINT{X: a.c.px(x), Y: a.c.px(y)}}
	imm.NewProc("ImmSetCompositionWindow").Call(ctx, uintptr(unsafe.Pointer(&form)))
}
