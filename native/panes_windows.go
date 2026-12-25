package main

import (
	"slices"

	"github.com/lxn/win"
)

// A page holds at most four live views. Only the focused pane owns the
// command bar, IME, selection, keyboard and file panel.
type pane struct {
	tab            *sessionTab
	frame, content rect
}

func (a *desktop) paneCount() int {
	if a.active == nil {
		return 1
	}
	if a.layout == 4 && len(a.tabs) >= 4 {
		return 4
	}
	if (a.layout == 2 || a.layout == 4) && len(a.tabs) >= 2 {
		return 2
	}
	return 1
}

func (a *desktop) setLayout(n int) {
	if n != 2 && n != 4 {
		n = 1
	}
	a.layout = n
	a.paneStart = 0
	a.views = nil
	a.dismissTabMenu()
	a.invalidate()
	if a.hwnd != 0 {
		win.SetTimer(a.hwnd, sizeTimer, 20, 0)
	}
}

func (a *desktop) panesChanged() {
	if a.layout > 1 {
		a.views = nil
		if a.hwnd != 0 {
			win.SetTimer(a.hwnd, sizeTimer, 25, 0)
		}
	}
}

func (a *desktop) visibleTab(t *sessionTab) bool {
	if t == a.active {
		return true
	}
	for _, v := range a.views {
		if v.tab == t {
			return true
		}
	}
	return false
}

func (a *desktop) splitViews(r rect, n int) []pane {
	pos := slices.Index(a.tabs, a.active)
	if pos < 0 || n < 2 || len(a.tabs) < n {
		return nil
	}
	start := clamp(a.paneStart, 0, len(a.tabs)-n)
	if pos < start || pos >= start+n {
		start = min(pos/n*n, len(a.tabs)-n)
	}
	a.paneStart = start
	h := (r.h - 44) / (n / 2)
	if h < 90 || r.w < 360 {
		return nil
	}
	views := make([]pane, 0, n)
	for i, t := range a.tabs[start : start+n] {
		x, y := r.x+i%2*(r.w/2), r.y+i/2*h
		w := r.w / 2
		if i%2 == 1 {
			w = r.right() - x
		}
		frame := rect{x, y, w - 1, h - 1}
		// drawCells reserves 44 logical pixels below the grid. In split
		// mode those pixels are virtual; the physical command bar is shared.
		content := rect{x, y + 24, w - 1, h - 25 + 44}
		views = append(views, pane{t, frame, content})
	}
	return views
}

func (a *desktop) drawPanes(r rect) {
	a.paneRegion = r
	a.views = a.splitViews(r, a.paneCount())
	if len(a.views) == 0 {
		a.drawTerminal(r)
		return
	}
	p := schemes[a.prefs.Theme]
	a.c.fill(r, p.edge)
	a.c.fill(rect{r.x, r.bottom() - 44, r.w, 44}, p.bg)
	for _, v := range a.views {
		v := v
		t := v.tab
		head := rect{v.frame.x, v.frame.y, v.frame.w, 24}
		fg, bg := p.sub, p.bar
		title := t.p.Name
		if t.state == "opening" {
			title += "  ·  正在连接"
		} else if !t.online() {
			title += "  ·  已断开"
		}
		if t == a.active {
			a.loc.term = v.content
			fg, bg = white, blue
		} else {
			a.area("pane-"+t.id, v.frame, "切换到 "+t.p.Name, func() {
				if a.tabByID(t.id) == t {
					a.activate(t)
				}
			})
		}
		a.c.fill(head, bg)
		a.c.text(head.pad(10, 0), title, 12, bold, fg, left)
		if t == a.active {
			a.area("pane-head-"+t.id, head, "双击切回单窗口", func() { a.focus("terminal") }).twice = func() { a.setLayout(1) }
		}
	}
	a.paintPanes(p, true)
	a.drawCommandBar(r)
}

func (a *desktop) paintPanes(p palette, all bool) {
	for _, v := range a.views {
		t := v.tab
		if !all && !t.paneDirty {
			continue
		}
		t.paneDirty = false
		box := v.content
		box.h -= 44
		clip := a.c.clip(box)
		a.c.fill(box, p.bg)
		if t.state == "opening" || t.term == nil {
			a.c.text(box, t.msg, 12, normal, p.sub, center)
		} else if t == a.active {
			a.drawOutput(v.content, p)
		} else {
			a.drawCells(t, p, v.content)
		}
		a.c.restore(clip)
	}
}
