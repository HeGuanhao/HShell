package main

import (
	"unsafe"

	"github.com/lxn/win"
)

// A tab owns the actions even when another session is receiving keyboard
// input. All hit boxes and drawing use the same logical (96 DPI) coordinates.
type tabMenu struct {
	target *sessionTab
	anchor rect
	frame  zone
	items  [3]zone
}

func (m *tabMenu) hit(x, y int) *zone {
	if m.target == nil || !m.frame.in(x, y) {
		return nil
	}
	for i := range m.items {
		if m.items[i].in(x, y) {
			return &m.items[i]
		}
	}
	return &m.frame
}

func (a *desktop) dismissTabMenu() {
	if a.tabMenu.target == nil {
		return
	}
	a.tabMenu = tabMenu{}
	a.down = ""
	a.invalidate()
}

func (a *desktop) mouseLeave() {
	a.dismissTabMenu()
	if a.hot != "" {
		a.hot = ""
		a.hoverCursor = 0
		a.schedule()
	}
}

// Let Windows notify us once. There is no cursor polling loop or recurring
// timer, even if the mouse remains on the same tab for hours.
func (a *desktop) trackTab(z *zone) {
	if z == nil || z.tab == nil || a.drag != "" || a.down != "" || a.modal != nil || a.hidden || a.closing {
		return
	}
	event := win.TRACKMOUSEEVENT{HwndTrack: a.hwnd, DwFlags: win.TME_HOVER | win.TME_LEAVE, DwHoverTime: 320}
	event.CbSize = uint32(unsafe.Sizeof(event))
	win.TrackMouseEvent(&event)
}

func (a *desktop) hoverTab(x, y int) {
	if a.modal != nil || a.hidden || a.closing || a.down != "" || a.drag != "" || a.tabMenu.target != nil {
		return
	}
	z := a.hit(x, y)
	if z == nil || z.tab == nil || z.id != a.hot || a.tabByID(z.tab.id) != z.tab {
		return
	}
	t := z.tab
	// The frame includes the narrow gap below the tab so moving onto an
	// action never passes through the terminal underneath it.
	const width = 302
	left := clamp(z.x+(z.w-width)/2, a.loc.files.x+6, a.w-width-7)
	m := &a.tabMenu
	m.target = t
	m.anchor = z.rect
	m.frame = zone{rect: rect{left, z.bottom(), width, 51}, id: "session-menu", tip: login(t.p)}
	x = left + 5
	for i, cmd := range tabCommands {
		r := rect{x, z.bottom() + 9, cmd.width, 33}
		m.items[i] = zone{rect: r, id: cmd.id, tip: cmd.title + " · " + t.p.Name,
			click: func() { a.requestTabAction(t, cmd.action) }}
		x += cmd.width + 6
	}
	m.items[2].tip = "重新连接所有已打开的会话"
	a.invalidate()
}

func (a *desktop) drawTabMenu() {
	m, c := &a.tabMenu, &a.c
	t := m.target
	if t == nil {
		return
	}
	b := m.frame.rect
	r := rect{b.x, b.y + 4, b.w, 43}
	if a.active != nil && schemes[a.prefs.Theme].light {
		c.box(rect{r.x + 1, r.y + 2, r.w, r.h}, 0xdbe4ef, 0xdbe4ef, 9)
	} else {
		c.box(rect{r.x + 1, r.y + 2, r.w, r.h}, 0x071222, 0x071222, 9)
	}
	c.box(r, white, border, 8)
	for i, cmd := range tabCommands {
		item := &m.items[i]
		row := item.rect
		if i != 0 {
			c.fill(rect{row.x - 3, row.y + 8, 1, 17}, border)
		}
		iconColor, fg, bg := blue, textColor, pale
		if cmd.action == disconnectTab {
			iconColor, bg = red, 0xffeeee
		}
		if !cmd.enabled(t) {
			iconColor, fg = hint, hint
		} else if item.id == a.hot {
			c.box(row, bg, bg, 5)
			fg = iconColor
		}
		c.symbol(rect{row.x + 11, row.y + 8, 16, 16}, cmd.icon, iconColor)
		c.text(rect{row.x + 34, row.y, row.w - 37, row.h}, cmd.label(t), 13, normal, fg, left)
	}
}

func (a *desktop) tabContext(t *sessionTab) {
	a.dismissTabMenu()
	items := make([]menuItem, 0, 6)
	for _, cmd := range tabCommands {
		item := menuItem{title: cmd.label(t)}
		if cmd.enabled(t) {
			item.do = func() { a.requestTabAction(t, cmd.action) }
		}
		items = append(items, item)
	}
	a.menu(append(items, menuItem{},
		menuAction("再开一个会话", func() { a.reconnectCopy(t) }),
		menuAction("关闭标签", func() { a.closeTab(t, true) }),
	)...)
}
