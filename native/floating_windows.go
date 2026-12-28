package main

import (
	"fmt"
	"slices"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// The two owned tool windows share the desktop's one UI thread, active
// session, transfer queue and sample timer. They never start an SSH channel.
const panelClass = "HShell.Panel.1"

var panelCallback uintptr

func init() {
	panelCallback = windows.NewCallback(dispatchPanel)
}

type floatingPanel struct {
	hwnd      win.HWND
	title     string
	monitor   bool
	tab       *sessionTab
	hot, down string
	redraw    bool
	wheel     int
	loc       layout
	areas     []zone
	c         canvas
}

func (a *desktop) detachButton(monitor bool, r rect) {
	id, icon, tip := "detach-files", "ExternalLink", "单击或拖出为独立窗口"
	if monitor {
		id = "detach-monitor"
	}
	if a.renderingPanel != nil {
		icon, tip = "Minimize2", "收回主窗口"
	}
	a.panelTool(id, r, icon, tip, a.panelColors().label, func() { a.toggleFloating(monitor) })
}

func (a *desktop) panel(monitor bool) *floatingPanel {
	if monitor {
		return a.floatMonitor
	}
	return a.floatFiles
}

func (a *desktop) toggleFloating(monitor bool) {
	if p := a.panel(monitor); p != nil {
		a.dockPanel(p)
		return
	}
	a.floatPanel(monitor, false)
}

func (a *desktop) panelTitle(monitor bool) string {
	name := "远程文件与传输"
	if monitor {
		name = "系统监控"
	} else if a.files.tasks {
		// The queue contains transfers from every tab, including closed ones.
		return "传输列表 · 全部终端 — " + appName
	}
	target := "未选择终端"
	if i := slices.Index(a.tabs, a.active); i >= 0 {
		target = terminalLabel(i, a.active.p)
	}
	return name + " · " + target + " — " + appName
}

func (a *desktop) floatPanel(monitor, drag bool) {
	if a.modal != nil || a.panel(monitor) != nil || a.closing || a.hwnd == 0 {
		return
	}
	name := wide(panelClass)
	if !a.panelClassReady {
		wc := win.WNDCLASSEX{Style: win.CS_DBLCLKS, LpfnWndProc: panelCallback, HInstance: a.inst, HCursor: systemCursor(32512), LpszClassName: name}
		wc.CbSize = uint32(unsafe.Sizeof(wc))
		if win.RegisterClassEx(&wc) == 0 {
			a.toast("无法初始化独立窗口", true)
			return
		}
		a.panelClassReady = true
	}
	var bounds win.RECT
	win.GetWindowRect(a.hwnd, &bounds)
	w, h := a.c.px(990), a.c.px(410)
	if monitor {
		w, h = a.c.px(316), a.c.px(855)
	}
	x, y := bounds.Left+(bounds.Right-bounds.Left-w)/2, bounds.Bottom-h-a.c.px(30)
	if monitor {
		x, y = bounds.Left+a.c.px(24), bounds.Top+a.c.px(34)
	}
	var pt win.POINT
	if drag && win.GetCursorPos(&pt) {
		x, y = pt.X-min(w/2, a.c.px(132)), pt.Y-a.c.px(11)
	}
	// Use a different window class from the single-instance activation target.
	style := uint32((win.WS_OVERLAPPEDWINDOW | win.WS_CLIPCHILDREN) &^ win.WS_MINIMIZEBOX)
	title := a.panelTitle(monitor)
	hwnd := win.CreateWindowEx(win.WS_EX_TOOLWINDOW, name, wide(title), style, x, y, w, h, a.hwnd, 0, a.inst, nil)
	if hwnd == 0 {
		a.toast("独立窗口创建失败，已保留原面板", true)
		return
	}
	p := &floatingPanel{hwnd: hwnd, monitor: monitor, title: title}
	p.c.dpi = max(96, int(win.GetDpiForWindow(hwnd)))
	// The immutable icon atlas is safe to share. Font and bitmap handles are per window.
	p.c.glyph, p.c.mask = a.c.glyph, a.c.mask
	if monitor {
		a.floatMonitor = p
		if a.prefs.NoSidebar {
			a.prefs.NoSidebar = false
			a.queueSample(50)
		}
	} else {
		a.floatFiles = p
		a.prefs.Folded = false
		a.moveFileFields(hwnd)
		win.DragAcceptFiles(hwnd, true)
	}
	var info win.MONITORINFO
	info.CbSize = uint32(unsafe.Sizeof(info))
	if win.GetMonitorInfo(win.MonitorFromWindow(hwnd, 2), &info) {
		b := info.RcWork
		w, h = min(w, b.Right-b.Left), min(h, b.Bottom-b.Top)
		x, y = max(b.Left, min(x, b.Right-w)), max(b.Top, min(y, b.Bottom-h))
		win.SetWindowPos(hwnd, 0, x, y, w, h, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
	}
	a.hot = ""
	a.prefsChanged()
	if drag && win.IsWindowVisible(a.hwnd) && !a.hidden {
		win.ShowWindow(hwnd, win.SW_SHOWNOACTIVATE)
		win.PostMessage(hwnd, win.WM_NCLBUTTONDOWN, 2, uintptr(uint16(pt.X))|uintptr(uint16(pt.Y))<<16)
	}
}

func (a *desktop) moveFileFields(parent win.HWND) {
	for _, key := range []string{"filter", "path"} {
		if f := a.fields[key]; f != nil {
			win.ShowWindow(f.hwnd, win.SW_HIDE)
			// Detach the old font before freeing a surface or switching DPI.
			win.SendMessage(f.hwnd, win.WM_SETFONT, 0, 0)
			f.shown, f.font, f.area = false, 0, win.RECT{}
			if win.GetParent(f.hwnd) != parent && win.SetParent(f.hwnd, parent) == 0 {
				win.DestroyWindow(f.hwnd)
				delete(a.fields, key)
			}
		}
	}
}

func (a *desktop) dockPanel(p *floatingPanel) {
	if p == nil || p != a.panel(p.monitor) {
		return
	}
	if p.monitor {
		a.floatMonitor = nil
	} else {
		a.floatFiles = nil
		a.moveFileFields(a.hwnd)
		a.fileFocus = false
	}
	win.DestroyWindow(p.hwnd)
	p.c.close()
	if a.ready && !a.closing && !a.stopping.Load() {
		a.prefsChanged()
	}
}

func (a *desktop) disposePanels() {
	a.dockPanel(a.floatMonitor)
	a.dockPanel(a.floatFiles)
}

func (a *desktop) hidePanels(release bool) {
	for _, p := range []*floatingPanel{a.floatMonitor, a.floatFiles} {
		if p == nil {
			continue
		}
		if win.IsWindowVisible(p.hwnd) {
			win.ShowWindow(p.hwnd, win.SW_HIDE)
		}
		if release && !a.painting {
			p.c.release()
		}
	}
}

func (a *desktop) renderPanels() {
	if a.floatMonitor == nil && a.floatFiles == nil {
		return
	}
	if a.hidden || a.modal != nil {
		a.hidePanels(false)
		return
	}
	for _, p := range []*floatingPanel{a.floatMonitor, a.floatFiles} {
		if p == nil {
			continue
		}
		var b win.RECT
		win.GetClientRect(p.hwnd, &b)
		if b.Right <= 0 || b.Bottom <= 0 {
			continue
		}
		dpi := max(96, int(win.GetDpiForWindow(p.hwnd)))
		if p.c.dpi != dpi && !p.monitor {
			a.moveFileFields(p.hwnd)
		}
		dc := win.GetDC(p.hwnd)
		if dc == 0 {
			continue
		}
		ok := p.c.size(dc, b.Right, b.Bottom, dpi)
		win.ReleaseDC(p.hwnd, dc)
		if !ok {
			continue
		}
		// Closing an earlier tab changes the number even if the active
		// session stays the same. Avoid repainting the caption on every frame.
		if title := a.panelTitle(p.monitor); title != p.title {
			sendWide.Call(uintptr(p.hwnd), win.WM_SETTEXT, 0, uintptr(unsafe.Pointer(wide(title))))
			p.title = title
		}
		a.paintPanel(p, rect{0, 0, p.c.logical(b.Right), p.c.logical(b.Bottom)})
		if !win.IsWindowVisible(p.hwnd) && win.IsWindowVisible(a.hwnd) {
			win.ShowWindow(p.hwnd, win.SW_SHOWNOACTIVATE)
		}
		win.InvalidateRect(p.hwnd, nil, false)
	}
}

// Only the drawing context is changed for the duration of synchronous painting.
// Event callbacks are invoked with the normal desktop already restored.
func (a *desktop) paintPanel(p *floatingPanel, r rect) {
	p.redraw = false
	if p.tab != a.active {
		p.down, p.hot, p.tab = "", "", a.active
	}
	clear(p.areas)
	p.areas = p.areas[:0]
	p.loc = layout{}
	swap := func() {
		a.c, p.c = p.c, a.c
		a.loc, p.loc = p.loc, a.loc
		a.areas, p.areas = p.areas, a.areas
		a.hot, p.hot = p.hot, a.hot
	}
	swap()
	a.renderingPanel = p
	defer func() { a.renderingPanel = nil; swap() }()
	r.h = max(0, r.h-24)
	if p.monitor {
		a.loc.left = r
		a.drawMonitor(r)
	} else {
		a.loc.files = r
		a.drawFiles(r)
	}
	// A detached file window can be on a different display from its tab.
	// Keep the connection and the action under the pointer identifiable.
	status := "未选择终端"
	transfers := !p.monitor && a.files.tasks
	if transfers {
		status = "全部终端的传输任务"
	} else if p.tab != nil {
		status = login(p.tab.p)
		if p.monitor && a.canSample() {
			status += fmt.Sprintf("  ·  采样间隔 %d 秒", a.prefs.sampleInterval(p.tab))
		}
	}
	if a.hot != "" {
		for i := len(a.areas) - 1; i >= 0; i-- {
			if z := a.areas[i]; z.id == a.hot && z.tip != "" {
				if p.monitor || transfers {
					status = z.tip
				} else {
					status += "  ·  " + z.tip
				}
				break
			}
		}
	}
	ui := a.panelColors()
	a.c.fill(rect{0, r.bottom(), r.w, 1}, ui.border)
	a.c.fill(rect{0, r.bottom() + 1, r.w, 23}, ui.rail)
	a.c.text(rect{11, r.bottom() + 1, r.w - 22, 23}, status, 12, normal, ui.label, left)
}

// Coalesce pointer changes with the window's own paint messages. Hovering
// over a file must not relayout the terminal and the other monitor.
func (p *floatingPanel) setHot(id string) {
	if p.hot == id {
		return
	}
	if p.hot == "" && id != "" {
		event := win.TRACKMOUSEEVENT{HwndTrack: p.hwnd, DwFlags: win.TME_LEAVE}
		event.CbSize = uint32(unsafe.Sizeof(event))
		win.TrackMouseEvent(&event)
	}
	p.hot, p.redraw = id, true
	win.InvalidateRect(p.hwnd, nil, false)
}

func dispatchPanel(hwnd win.HWND, msg uint32, w, l uintptr) uintptr {
	a := currentDesktop
	if a == nil {
		return win.DefWindowProc(hwnd, msg, w, l)
	}
	p := a.floatMonitor
	if p == nil || p.hwnd != hwnd {
		p = a.floatFiles
	}
	if p == nil || p.hwnd != hwnd {
		return win.DefWindowProc(hwnd, msg, w, l)
	}
	switch msg {
	case win.WM_GETMINMAXINFO:
		if l != 0 {
			sz := win.POINT{X: p.c.px(640), Y: p.c.px(230)}
			if p.monitor {
				sz = win.POINT{X: p.c.px(252), Y: p.c.px(288)}
			}
			moveMemory.Call(l+unsafe.Offsetof(win.MINMAXINFO{}.PtMinTrackSize), uintptr(unsafe.Pointer(&sz)), unsafe.Sizeof(sz))
		}
		return 0
	case win.WM_CLOSE:
		a.dockPanel(p)
		return 0
	case win.WM_DESTROY:
		// Windows destroys owned windows just before the owner itself.
		if p.monitor {
			a.floatMonitor = nil
		} else {
			a.floatFiles = nil
		}
		p.c.close()
		return 0
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		if dc := win.BeginPaint(hwnd, &ps); dc != 0 {
			if p.c.dc != 0 && p != a.renderingPanel {
				if p.redraw && a.ready && !a.hidden && !a.closing && !a.painting && a.renderingPanel == nil && a.modal == nil && p.tab == a.active {
					a.painting = true
					a.paintPanel(p, rect{0, 0, p.c.logical(p.c.w), p.c.logical(p.c.h)})
					a.painting = false
				}
				win.BitBlt(dc, 0, 0, p.c.w, p.c.h, p.c.dc, 0, 0, win.SRCCOPY)
			}
			win.EndPaint(hwnd, &ps)
		}
		return 0
	case wmDPIChanged:
		if l != 0 {
			var r win.RECT
			moveMemory.Call(uintptr(unsafe.Pointer(&r)), l, unsafe.Sizeof(r))
			win.SetWindowPos(hwnd, 0, r.Left, r.Top, r.Right-r.Left, r.Bottom-r.Top, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
		}
		a.invalidate()
		return 0
	case win.WM_SIZE:
		a.invalidate()
		return 0
	case win.WM_ENTERMENULOOP, win.WM_ENTERSIZEMOVE:
		a.nativeLoops.Add(1)
	case win.WM_EXITMENULOOP, win.WM_EXITSIZEMOVE:
		a.nativeLoops.Add(-1)
	case win.WM_CTLCOLOREDIT, win.WM_CTLCOLORSTATIC:
		if r := a.editColor(win.HWND(l), win.HDC(w)); r != 0 {
			return r
		}
	case win.WM_COMMAND:
		if uint16(w>>16) == win.EN_CHANGE {
			a.changed(win.HWND(l))
		}
		return 0
	case win.WM_DROPFILES:
		if a.modal == nil && p.tab == a.active && !p.monitor {
			a.dropPanel(win.HDROP(w), &p.c, p.loc.files)
		} else {
			win.DragFinish(win.HDROP(w))
		}
		return 0
	case win.WM_MOUSEWHEEL:
		if a.modal == nil && p.tab == a.active && a.renderingPanel == nil {
			pt := win.POINT{X: int32(int16(l)), Y: int32(int16(l >> 16))}
			win.ScreenToClient(hwnd, &pt)
			a.handleWheel(p.loc, p.c.logical(pt.X), p.c.logical(pt.Y), int(int16(w>>16)), &p.wheel, false)
		}
		return 0
	case win.WM_ACTIVATE:
		if uint16(w) == 0 {
			p.down = ""
			p.setHot("")
		}
	case win.WM_MOUSELEAVE:
		p.setHot("")
		p.down = ""
		return 0
	case win.WM_LBUTTONDOWN, win.WM_LBUTTONUP, win.WM_RBUTTONUP, win.WM_LBUTTONDBLCLK, win.WM_MOUSEMOVE:
		if a.modal == nil && p.tab == a.active && !a.closing && a.renderingPanel == nil {
			a.panelPointer(p, msg, p.c.logical(int32(int16(l))), p.c.logical(int32(int16(l>>16))))
		}
		return 0
	}
	return win.DefWindowProc(hwnd, msg, w, l)
}

func (a *desktop) panelPointer(p *floatingPanel, msg uint32, x, y int) {
	var z *zone
	for i := len(p.areas) - 1; i >= 0; i-- {
		if p.areas[i].in(x, y) {
			z = &p.areas[i]
			break
		}
	}
	id := ""
	if z != nil {
		id = z.id
	}
	switch msg {
	case win.WM_MOUSEMOVE:
		p.setHot(id)
		if z != nil && (z.click != nil || z.twice != nil) {
			win.SetCursor(systemCursor(32649))
		}
		return
	case win.WM_LBUTTONDOWN:
		p.down = id
		win.SetFocus(p.hwnd)
		a.fileFocus = p.loc.table.in(x, y) || p.loc.tree.in(x, y)
		if p.loc.tree.in(x, y) {
			a.files.clearPicked()
			a.invalidate()
		}
		if a.fileFocus && p.tab.online() {
			a.remote.Activity(p.tab.id)
		}
	case win.WM_LBUTTONUP:
		down := p.down
		p.down = ""
		if z != nil && z.click != nil && down == id {
			z.click()
		}
	case win.WM_LBUTTONDBLCLK:
		p.down = ""
		if z != nil && z.twice != nil {
			z.twice()
		}
	case win.WM_RBUTTONUP:
		if z != nil && z.menu != nil {
			z.menu()
		}
	}
	if a.modal != nil {
		win.SetForegroundWindow(a.hwnd)
		a.invalidate()
	}
}
