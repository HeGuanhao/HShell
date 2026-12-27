package main

import (
	"strings"
	"time"
	"unicode"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/diag"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/lxn/win"
)

var doubleClickTime = user.NewProc("GetDoubleClickTime")

type selectionDrag struct {
	start, end uv.Position
	mode       string
}
type multiClick struct {
	tab  *sessionTab
	cell uv.Position
	at   time.Time
}

func (t *sessionTab) clearSelection() {
	t.selection = false
	t.block = false
	t.picked = ""
}
func (t *sessionTab) liveText() string {
	if t == nil || !t.selection || t.term == nil {
		return ""
	}
	if !t.block {
		return strings.ReplaceAll(t.term.Text(t.start, t.end), "\n", "\r\n")
	}
	left, right := min(t.start.X, t.end.X), max(t.start.X, t.end.X)
	lo, hi := min(t.start.Y, t.end.Y), max(t.start.Y, t.end.Y)
	var b strings.Builder
	for y := lo; y <= hi; y++ {
		if y > lo {
			b.WriteString("\r\n")
		}
		b.WriteString(strings.TrimRight(t.term.Text(uv.Pos(left, y), uv.Pos(right, y)), " "))
	}
	return b.String()
}

func (t *sessionTab) text() string {
	if t == nil || !t.selection {
		return ""
	}
	if t.picked != "" {
		return t.picked
	}
	return t.liveText()
}

func (a *desktop) finishSelection(alwaysCopy bool) {
	t := a.active
	if t == nil || !t.selection {
		return
	}
	s := t.liveText()
	if s == "" {
		t.clearSelection()
		a.invalidate()
		return
	}
	if len(s) > 2<<20 {
		t.clearSelection()
		a.problem(diag.Clipboard, "选区超过 2 MiB，请缩小范围")
		return
	}
	// Keep exactly what was selected even if a log stream scrolls before
	// the next click. A later SSH write must not change what gets pasted.
	t.picked = s
	if alwaysCopy || !a.prefs.ManualCopy {
		if err := clip.put(a.hwnd, s); err != nil {
			a.warn(err)
		} else {
			a.notify(soundCopy)
			a.copied = true
			win.SetTimer(a.hwnd, copyTimer, 1200, 0)
		}
	}
	a.invalidate()
}
func (a *desktop) beginSelection(pos uv.Position, double, extend, block bool) {
	t := a.active
	now := time.Now()
	last := a.lastClick
	a.lastClick = multiClick{}
	window, _, _ := doubleClickTime.Call()
	line := a.onNumber() || (!double && t == last.tab && pos == last.cell && now.Sub(last.at) <= time.Duration(window)*time.Millisecond)
	mode := "character"
	switch {
	case line:
		t.clearSelection()
		t.start, t.end = uv.Pos(0, pos.Y), uv.Pos(t.term.Width()-1, pos.Y)
		t.selection = true
		mode = "line"
	case double:
		t.clearSelection()
		t.word(pos)
		a.lastClick = multiClick{t, pos, now}
		mode = "word"
	case extend && t.selection:
		t.picked = ""
		t.end = pos
	default:
		t.clearSelection()
		t.block = block
		t.start, t.end = pos, pos
	}
	a.dragSelection = selectionDrag{t.start, t.end, mode}
	a.drag = "selection"
	win.SetCapture(a.hwnd)
	if double || line {
		a.finishSelection(true)
	}
	a.invalidate()
}
func (a *desktop) extendSelection(pos uv.Position) {
	t, d := a.active, a.dragSelection
	if t == nil || t.term == nil {
		return
	}
	oldStart, oldEnd := t.start, t.end
	before := pos.Y < d.start.Y || pos.Y == d.start.Y && pos.X < d.start.X
	switch d.mode {
	case "line":
		t.start, t.end = uv.Pos(0, min(d.start.Y, pos.Y)), uv.Pos(t.term.Width()-1, max(d.end.Y, pos.Y))
		t.selection = true
	case "word":
		t.word(pos)
		if before {
			t.end = d.end
		} else {
			t.start = d.start
		}
		t.selection = true
	default:
		t.end = pos
		t.selection = t.start != pos
	}
	if oldStart != t.start || oldEnd != t.end {
		t.picked = ""
		a.lastClick = multiClick{}
		a.schedule()
	}
}

func (a *desktop) onNumber() bool {
	return a.prefs.LineNumbers && a.mx >= a.loc.term.x && a.mx < a.loc.term.x+a.gutter()+4
}

// Only arm a timer while the mouse is captured beyond a terminal edge.
func (a *desktop) selectionScroll(tick bool) {
	t := a.active
	if a.drag != "selection" || t == nil || t.term == nil || t.term.IsAltScreen() || a.hidden || a.closing || a.modal != nil {
		return
	}
	distance := 0
	if a.my < a.loc.term.y+5 {
		distance = a.loc.term.y + 5 - a.my
	} else if a.my >= a.loc.term.bottom()-44 {
		distance = a.loc.term.bottom() - 45 - a.my
	}
	if distance == 0 {
		return
	}
	step := clamp(distance/13, -8, 8)
	if step == 0 {
		step = 1
		if distance < 0 {
			step = -1
		}
	}
	old := t.term.ScrollOffset()
	next := clamp(old+step, 0, t.term.ScrollbackLen())
	if next == old {
		return
	}
	if tick {
		t.term.SetScrollOffset(next)
		a.extendSelection(a.hitCell(a.mx, a.my))
		a.schedule()
	}
	if !a.scrollArmed {
		a.scrollArmed = win.SetTimer(a.hwnd, selectionTimer, 50, 0) != 0
	}
}
func (a *desktop) stopSelectionScroll() {
	if a.scrollArmed {
		win.KillTimer(a.hwnd, selectionTimer)
		a.scrollArmed = false
	}
}

func (a *desktop) pasteSelected() {
	if t := a.active; t != nil && t.selection {
		if s := t.text(); s != "" {
			a.pasteText(s)
		}
		return
	}
	a.paste()
}

func (a *desktop) pasteText(s string) {
	t := a.active
	if !t.online() || t.term == nil || s == "" {
		return
	}
	if len(s) > 2<<20 {
		a.problem(diag.Clipboard, "粘贴超过 2 MiB，建议通过文件上传")
		return
	}
	a.remote.Activity(t.id)
	if strings.IndexFunc(s, unicode.IsControl) >= 0 && !a.allowCommand(t, s, "粘贴", true) {
		return
	}
	if a.closing || a.active != t || !t.online() || t.term == nil {
		return
	}
	t.clearSelection()
	t.term.SetScrollOffset(0)
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r")
	if !t.term.IsAltScreen() {
		t.pending.Add(s)
	}
	t.term.Paste(s)
	a.fileFocus = false
	a.focus("terminal")
	a.invalidate()
}

func (a *desktop) leftInTerminal(pos uv.Position, double bool) {
	t := a.active
	if t.mouseOn() && !a.onNumber() && !keyDown(win.VK_SHIFT) {
		a.drag = "mouse"
		t.term.SendMouse(cvt.MouseClick{X: pos.X, Y: pos.Y, Button: cvt.MouseLeft, Mod: mods()})
		win.SetCapture(a.hwnd)
		return
	}
	a.beginSelection(pos, double, keyDown(win.VK_SHIFT), keyDown(win.VK_MENU))
}
