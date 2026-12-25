package main

import (
	"fmt"
	"image/color"
	"regexp"
	"strings"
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
}

var schemes = []palette{
	{navy, 0xe0eaf6, darkBar, soft, 0x2c4663, 0x78e2c4, 0x355b82},
	{0x16191f, 0xe0e7f1, 0x0f1217, 0xbec6d4, 0x374150, 0x86e5bd, 0x44505e},
	{0xfafbfe, 0x172943, 0xe9eff5, 0x3e5773, 0xc8d3e3, 0x2768cf, 0xb9d7ff},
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

func (a *desktop) cellSize() (int, int) { return (a.prefs.Font*3 + 2) / 5, a.prefs.Font + 6 }
func (a *desktop) cellCount() (int, int) {
	r := a.loc.term
	if r.w == 0 {
		return 120, 24
	}
	w, h := a.cellSize()
	return clamp((r.w-28)/w, 12, 600), clamp((r.h-58)/h, 2, 250)
}
func (a *desktop) resizeTerminal() {
	t := a.active
	if t == nil || t.term == nil || a.hidden {
		return
	}
	cols, rows := a.cellCount()
	if t.term.Width() != cols || t.term.Height() != rows {
		t.selection = false
		t.term.Resize(cols, rows)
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
	if s.Y > e.Y || s.Y == e.Y && s.X > e.X {
		s, e = e, s
	}
	return (y > s.Y || y == s.Y && x >= s.X) && (y < e.Y || y == e.Y && x <= e.X)
}
func (t *sessionTab) text() string {
	if t == nil || !t.selection || t.term == nil {
		return ""
	}
	return strings.ReplaceAll(t.term.Text(t.start, t.end), "\n", "\r\n")
}
func (a *desktop) hitCell(x, y int) uv.Position {
	w, h := a.cellSize()
	e := a.active.term
	return uv.Pos(clamp((x-a.loc.term.x-14)/w, 0, e.Width()-1), clamp((y-a.loc.term.y-10)/h, 0, e.Height()-1)-e.ScrollOffset())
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
	if s == "" {
		return
	}
	if len(s) > 2<<20 {
		a.toast("粘贴超过 2 MiB，建议通过文件上传", true)
		return
	}
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		preview := s
		if len(preview) > 480 {
			preview = preview[:480] + "…"
		}
		if !a.confirm("确认粘贴", "内容包含换行或控制字符，可能直接执行。确定粘贴吗？\n\n"+preview) {
			return
		}
	}
	if a.active != t || !t.online() {
		return
	}
	t.selection = false
	t.term.SetScrollOffset(0)
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r")
	t.term.Paste(s)
	a.focus("terminal")
	a.invalidate()
}

func (a *desktop) toggleFind(on bool) {
	if a.active == nil || a.active.term == nil {
		return
	}
	t := a.active
	t.finding = on
	if on {
		a.focusNext = "query"
	} else {
		a.focus("terminal")
		t.selection = false
	}
	a.invalidate()
}
func (a *desktop) find(step int) {
	t := a.active
	if t == nil || t.term == nil {
		return
	}
	query := a.value("query")
	if query == "" {
		return
	}
	matches := t.term.Search(regexp.MustCompile("(?i)" + regexp.QuoteMeta(query)))
	t.findTotal = len(matches)
	if len(matches) == 0 {
		t.selection = false
		t.findQuery = query
		a.toast("没有找到匹配的内容", false)
		return
	}
	if t.findQuery != query {
		t.findIndex = len(matches) - 1
	} else {
		t.findIndex = (t.findIndex + step + len(matches)) % len(matches)
	}
	t.findQuery = query
	m := matches[t.findIndex]
	t.start, t.end, t.selection = m.Start, m.End, true
	n := t.term.Height()
	t.term.SetScrollOffset(max(0, -m.Start.Y+n/3))
	a.invalidate()
}

type runStyle struct {
	fg, bg ink
	style  int
}

func (a *desktop) drawCells(t *sessionTab, p palette, r rect) {
	e, c := t.term, &a.c
	if e == nil {
		return
	}
	cw, ch := a.cellSize()
	x0, y0 := r.x+14, r.y+10
	pos := e.CursorPosition()
	offset := e.ScrollOffset()
	showCursor := offset == 0 && t.online() && !e.CursorHidden() && a.modal == nil
	clip := c.clip(rect{x0, y0, r.w - 21, r.h - 55})
	defer c.restore(clip)
	// Position each glyph at its cell boundary. GetTextExtent alone drifts
	// across mixed narrow/CJK runs, especially at fractional DPI settings.
	var chars [1536]uint16
	var advances [1536]int32
	limitW, limitH := min(e.Width(), (r.w-10)/cw), min(e.Height(), (r.h-40)/ch)
	var style runStyle
	for row := 0; row < limitH; row++ {
		y := y0 + row*ch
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
			prev := win.SelectObject(c.dc, win.HGDIOBJ(c.font(a.prefs.Font, style.style)))
			win.SetTextColor(c.dc, bgr(style.fg))
			top := c.px(y + 2)
			if style.style&mono == 0 {
				top = c.px(y)
			}
			extText.Call(uintptr(c.dc), uintptr(c.px(line.x)), uintptr(top), 0, 0, uintptr(unsafe.Pointer(&chars[0])), uintptr(count), uintptr(unsafe.Pointer(&advances[0])))
			win.SelectObject(c.dc, prev)
			count = 0
		}
		for col := 0; col < limitW; {
			cell := t.cell(col, row-offset)
			width := 1
			content := " "
			s := runStyle{p.fg, p.bg, mono}
			if cell != nil {
				width = max(1, cell.Width)
				if cell.Content != "" {
					content = cell.Content
				}
				st := cell.Style
				s.fg = termInk(st.Fg, p.fg, a.prefs.Theme == 2)
				s.bg = termInk(st.Bg, p.bg, a.prefs.Theme == 2)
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
			if t.selected(col, row-offset) || width == 2 && t.selected(col+1, row-offset) {
				s.bg = p.sel
				s.fg = p.fg
			}
			if showCursor && pos.X == col && pos.Y == row {
				s.bg = p.cursor
				s.fg = p.bg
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
	box := rect{r.x + 12, r.bottom() - 43, r.w - 24, 34}
	a.loc.command = box
	c.box(box, p.bar, p.edge, 6)
	if t.state == "closed" {
		c.symbol(rect{box.x + 10, box.y + 9, 16, 16}, "Unplug", red)
		c.text(rect{box.x + 35, box.y, box.w - 235, 34}, t.msg, 12, normal, p.sub, left)
		a.link("edit-session", rect{box.right() - 198, box.y + 2, 91, 30}, "编辑连接", "SquarePen", sky, func() { a.reconnect(t, true) })
		a.button("retry", rect{box.right() - 104, box.y + 3, 99, 28}, "重新连接", "PlugZap", true, func() { a.reconnect(t, false) })
	} else {
		c.symbol(rect{box.x + 10, box.y + 9, 17, 17}, "Terminal", sky)
		x := box.right() - 8
		for _, v := range []struct {
			icon, tip string
			click     func()
		}{
			{"Unplug", "断开连接", func() {
				if a.confirm("断开连接", "将断开当前 SSH 会话并取消未完成的传输。确定继续吗？") {
					a.remote.Stop(t.id)
				}
			}},
			{"Brush", "清除滚动历史", func() { t.term.ClearScrollback(); t.selection = false; a.invalidate() }},
			{"ClipboardPaste", "粘贴 · 右键 / Ctrl+V", a.paste}, {"Copy", "复制 · 双击选词 / Ctrl+Shift+C", a.terminalCopy},
			{"Search", "查找 · Ctrl+Shift+F", func() { a.toggleFind(!t.finding) }},
		} {
			x -= 27
			a.tool("term-"+v.icon, rect{x, box.y + 4, 26, 26}, v.icon, v.tip, p.sub, v.click)
		}
		x -= 75
		c.text(rect{x, box.y, 70, 34}, fmt.Sprintf("%d × %d", t.term.Width(), t.term.Height()), 12, mono, p.sub, center)
		x -= 27
		a.tool("send", rect{x, box.y + 4, 26, 26}, "CornerDownLeft", "发送命令 · Enter", sky, a.sendCommand)
		a.field("command", rect{box.x + 35, box.y + 8, x - box.x - 39, 19}, t.draft, "输入命令，Enter 发送，↑ ↓ 查看历史，Esc 返回终端", p.fg, p.bar, mono, 14, false)
	}
	if t.finding {
		sr := rect{r.right() - 340, r.y + 8, 325, 38}
		c.box(sr, p.bar, p.edge, 6)
		a.field("query", rect{sr.x + 10, sr.y + 9, 155, 20}, "", "查找终端内容", p.fg, p.bar, normal, 13, false)
		if t.findQuery != "" && t.findTotal > 0 {
			c.text(rect{sr.x + 165, sr.y, 72, 38}, fmt.Sprintf("%d/%d", t.findIndex+1, t.findTotal), 12, mono, p.sub, center)
		}
		a.tool("prev-result", rect{sr.x + 238, sr.y + 5, 27, 27}, "ArrowUp", "上一处", p.sub, func() { a.find(-1) })
		a.tool("next-result", rect{sr.x + 265, sr.y + 5, 27, 27}, "ArrowDown", "下一处", p.sub, func() { a.find(1) })
		a.tool("quit-find", rect{sr.x + 292, sr.y + 5, 27, 27}, "X", "关闭查找", p.sub, func() { a.toggleFind(false) })
	}
}
func (a *desktop) positionIME() {
	if !a.active.online() || a.modal != nil {
		return
	}
	e := a.active.term
	pos := e.CursorPosition()
	w, h := a.cellSize()
	x, y := a.loc.term.x+14+pos.X*w, a.loc.term.y+10+pos.Y*h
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
