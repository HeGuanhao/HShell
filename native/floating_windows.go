package main

import (
	"fmt"
	"slices"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// All panels share the desktop's UI thread, active session and sample timer.
// The monitor and files are owned windows. Device tables are ordinary
// windows so the terminal can come to the front even on a single display.
const panelClass = "HShell.Panel.1"

type panelKind uint8

const (
	panelFiles panelKind = iota
	panelMonitor
	panelNetwork
	panelDisk
	panelCount
)

func (k panelKind) details() bool { return k == panelNetwork || k == panelDisk }

var panelCallback uintptr

func init() {
	panelCallback = windows.NewCallback(dispatchPanel)
}

type floatingPanel struct {
	hwnd      win.HWND
	title     string
	caption   *panelPalette
	kind      panelKind
	metrics   metricTable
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

func (a *desktop) panels() [panelCount]*floatingPanel {
	return [panelCount]*floatingPanel{
		panelFiles:   a.floatFiles,
		panelMonitor: a.floatMonitor,
		panelNetwork: a.floatNetwork,
		panelDisk:    a.floatDisk,
	}
}

func (a *desktop) panelForWindow(hwnd win.HWND) *floatingPanel {
	for _, p := range a.panels() {
		if p != nil && p.hwnd == hwnd {
			return p
		}
	}
	return nil
}

func (a *desktop) toggleFloating(monitor bool) {
	p := a.floatFiles
	if monitor {
		p = a.floatMonitor
	}
	if p != nil {
		a.closePanel(p)
		return
	}
	a.floatPanel(monitor, false)
}

func (a *desktop) panelTitle(kind panelKind) string {
	name := "远程文件与传输"
	switch kind {
	case panelNetwork:
		name = "网卡流量明细"
	case panelDisk:
		name = "磁盘 I/O 明细"
	case panelMonitor:
		name = "系统监控"
	case panelFiles:
		if a.files.tasks {
			// The queue contains transfers from every tab, including closed ones.
			return "传输列表 · 全部终端 — " + appName
		}
	}
	target := "未选择终端"
	if i := slices.Index(a.tabs, a.active); i >= 0 {
		target = terminalLabel(i, a.active.p)
	}
	return name + " · " + target + " — " + appName
}

func (a *desktop) floatPanel(monitor, drag bool) {
	kind := panelFiles
	if monitor {
		kind = panelMonitor
	}
	a.createPanel(kind, drag)
}

func (a *desktop) createPanel(kind panelKind, drag bool) {
	if a.modal != nil || a.panels()[kind] != nil || a.closing || a.hwnd == 0 {
		return
	}
	name := wide(panelClass)
	if !a.panelClassReady {
		wc := win.WNDCLASSEX{Style: win.CS_DBLCLKS, LpfnWndProc: panelCallback, HInstance: a.inst, HCursor: systemCursor(32512), LpszClassName: name,
			HIcon: a.windowIcon(iconBig, a.icons.dpi), HIconSm: a.windowIcon(iconSmall, a.icons.dpi)}
		wc.CbSize = uint32(unsafe.Sizeof(wc))
		if win.RegisterClassEx(&wc) == 0 {
			a.toast("无法初始化独立窗口", true)
			return
		}
		a.panelClassReady = true
	}
	var bounds win.RECT
	anchor, scale := a.hwnd, &a.c
	if kind.details() && a.floatMonitor != nil {
		anchor, scale = a.floatMonitor.hwnd, &a.floatMonitor.c
	}
	win.GetWindowRect(anchor, &bounds)
	w, h := scale.px(990), scale.px(410)
	x, y := bounds.Left+(bounds.Right-bounds.Left-w)/2, bounds.Bottom-h-a.c.px(30)
	style := uint32(win.WS_OVERLAPPEDWINDOW | win.WS_CLIPCHILDREN)
	// Ownership keeps the two panels with HShell. A regular caption gives
	// them a full-size, DPI-aware close button instead of the tiny tool X.
	exStyle, owner := uint32(0), a.hwnd
	if kind.details() {
		exStyle, owner = win.WS_EX_APPWINDOW, 0
		// Fit small device lists on first open. Subsequent refreshes keep
		// the size and position the user chose.
		rows := 10
		if t := a.active; t != nil && t.stats != nil {
			rows = len(t.stats.Disks)
			if kind == panelNetwork {
				rows = len(t.stats.Interfaces)
			}
		}
		w, h = scale.px(940), scale.px(230+30*clamp(rows, 3, 10))
		x, y = bounds.Right-w-scale.px(24), bounds.Bottom-h-scale.px(32)
		if a.floatMonitor != nil {
			x, y = bounds.Right+scale.px(8), bounds.Top
		}
		if a.floatNetwork != nil || a.floatDisk != nil {
			x, y = x-scale.px(32), y+scale.px(32)
		}
	} else {
		style &^= win.WS_MINIMIZEBOX
	}
	if kind == panelMonitor {
		w, h = a.c.px(316), a.c.px(855)
		x, y = bounds.Left+a.c.px(24), bounds.Top+a.c.px(34)
	}
	var pt win.POINT
	if drag && win.GetCursorPos(&pt) {
		x, y = pt.X-min(w/2, a.c.px(132)), pt.Y-a.c.px(11)
	}
	// Use a different window class from the single-instance activation target.
	title := a.panelTitle(kind)
	hwnd := win.CreateWindowEx(exStyle, name, wide(title), style, x, y, w, h, owner, 0, a.inst, nil)
	if hwnd == 0 {
		a.toast("独立窗口创建失败，已保留原面板", true)
		return
	}
	p := &floatingPanel{hwnd: hwnd, kind: kind, title: title}
	p.metrics.column = serverOrder
	p.c.dpi = max(96, int(win.GetDpiForWindow(hwnd)))
	// The immutable icon atlas is safe to share. Font and bitmap handles are per window.
	p.c.glyph, p.c.mask = a.c.glyph, a.c.mask
	switch kind {
	case panelNetwork:
		a.floatNetwork = p
	case panelDisk:
		a.floatDisk = p
	case panelMonitor:
		a.floatMonitor = p
		if a.prefs.NoSidebar {
			a.prefs.NoSidebar = false
			a.queueSample(50)
		}
	case panelFiles:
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
	if kind.details() {
		a.invalidate()
		return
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

func (a *desktop) closePanel(p *floatingPanel) {
	if p == nil || a.panelForWindow(p.hwnd) != p {
		return
	}
	if p.kind == panelFiles {
		a.moveFileFields(a.hwnd)
		a.fileFocus = false
	}
	win.DestroyWindow(p.hwnd)
	if !p.kind.details() && a.ready && !a.closing && !a.stopping.Load() {
		a.prefsChanged()
	}
}

func (a *desktop) disposePanels() {
	for _, p := range a.panels() {
		a.closePanel(p)
	}
}

func (a *desktop) hidePanels(release bool) {
	for _, p := range a.panels() {
		if p == nil || p.hwnd == 0 {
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

// Let Windows handle hit testing, hover, snapping and the system menu.
// Unsupported DWM attributes fall back to the native caption colors.
func (p *floatingPanel) styleCaption(ui *panelPalette) {
	if p.caption == ui {
		return
	}
	p.caption = ui
	var contrast win.HIGHCONTRAST
	contrast.CbSize = uint32(unsafe.Sizeof(contrast))
	const systemColor = ^uint32(0)
	dark, bg, fg := uint32(0), systemColor, systemColor
	if win.SystemParametersInfo(win.SPI_GETHIGHCONTRAST, contrast.CbSize, unsafe.Pointer(&contrast), 0) && contrast.DwFlags&win.HCF_HIGHCONTRASTON == 0 {
		if ui == &darkPanels {
			dark = 1
		}
		bg, fg = uint32(bgr(ui.rail)), uint32(bgr(ui.text))
	}
	set := func(attr, value uint32) {
		_ = windows.DwmSetWindowAttribute(windows.HWND(p.hwnd), attr, unsafe.Pointer(&value), uint32(unsafe.Sizeof(value)))
	}
	set(windows.DWMWA_USE_IMMERSIVE_DARK_MODE, dark)
	set(windows.DWMWA_CAPTION_COLOR, bg)
	set(windows.DWMWA_TEXT_COLOR, fg)
}

func (a *desktop) renderPanels() {
	if a.hidden || a.modal != nil {
		a.hidePanels(false)
		return
	}
	for _, p := range a.panels() {
		if p == nil || p.hwnd == 0 {
			continue
		}
		p.styleCaption(a.panelColors())
		if title := a.panelTitle(p.kind); title != p.title {
			sendWide.Call(uintptr(p.hwnd), win.WM_SETTEXT, 0, uintptr(unsafe.Pointer(wide(title))))
			p.title = title
		}
		if p.kind.details() && win.IsIconic(p.hwnd) {
			if p.tab != a.active {
				p.tab, p.metrics.view = nil, metricView{}
			}
			if !win.IsWindowVisible(p.hwnd) && win.IsWindowVisible(a.hwnd) {
				win.ShowWindow(p.hwnd, win.SW_SHOWMINNOACTIVE)
			}
			continue
		}
		var b win.RECT
		win.GetClientRect(p.hwnd, &b)
		if b.Right <= 0 || b.Bottom <= 0 {
			continue
		}
		dpi := max(96, int(win.GetDpiForWindow(p.hwnd)))
		if p.c.dpi != dpi && p.kind == panelFiles {
			a.moveFileFields(p.hwnd)
		}
		// Typing and terminal output don't change a device table. Avoid
		// sorting and formatting it for every frame of the main window.
		if p.kind.details() && !p.redraw && p.tab == a.active && p.c.dc != 0 &&
			p.c.w == b.Right && p.c.h == b.Bottom && p.c.dpi == dpi && p.metrics.view == a.metricView(p.kind) {
			if !win.IsWindowVisible(p.hwnd) && win.IsWindowVisible(a.hwnd) {
				win.ShowWindow(p.hwnd, win.SW_SHOWNA)
			}
			continue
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
		a.paintPanel(p, rect{0, 0, p.c.logical(b.Right), p.c.logical(b.Bottom)})
		if p.hwnd == 0 {
			continue
		}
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
		p.wheel, p.metrics.top = 0, 0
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
	defer func() {
		a.renderingPanel = nil
		swap()
		if p.hwnd == 0 {
			p.c.close()
		}
	}()
	if p.kind.details() {
		a.drawMetrics(r, p)
		return
	}
	r.h = max(0, r.h-24)
	if p.kind == panelMonitor {
		a.loc.left = r
		a.drawMonitor(r)
	} else {
		a.loc.files = r
		a.drawFiles(r)
	}
	// A detached file window can be on a different display from its tab.
	// Keep the connection and the action under the pointer identifiable.
	status := "未选择终端"
	transfers := p.kind == panelFiles && a.files.tasks
	if transfers {
		status = "全部终端的传输任务"
	} else if p.tab != nil {
		status = login(p.tab.p)
		if p.kind == panelMonitor && a.canSample() {
			status += fmt.Sprintf("  ·  采样间隔 %d 秒", a.prefs.sampleInterval(p.tab))
		}
	}
	if a.hot != "" {
		for i := len(a.areas) - 1; i >= 0; i-- {
			if z := a.areas[i]; z.id == a.hot && z.tip != "" {
				if p.kind == panelMonitor || transfers {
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
	p.hot = id
	p.invalidate()
}

func (p *floatingPanel) invalidate() {
	if p.hwnd == 0 {
		return
	}
	p.redraw = true
	win.InvalidateRect(p.hwnd, nil, false)
}

func dispatchPanel(hwnd win.HWND, msg uint32, w, l uintptr) uintptr {
	a := currentDesktop
	if a == nil {
		return win.DefWindowProc(hwnd, msg, w, l)
	}
	p := a.panelForWindow(hwnd)
	if p == nil {
		return win.DefWindowProc(hwnd, msg, w, l)
	}
	switch msg {
	case win.WM_SETTINGCHANGE, win.WM_THEMECHANGED:
		p.caption = nil
		a.invalidate()
	case win.WM_GETMINMAXINFO:
		if l != 0 {
			sz := win.POINT{X: p.c.px(640), Y: p.c.px(230)}
			if p.kind.details() {
				sz = win.POINT{X: p.c.px(800), Y: p.c.px(320)}
			} else if p.kind == panelMonitor {
				sz = win.POINT{X: p.c.px(252), Y: p.c.px(288)}
			}
			moveMemory.Call(l+unsafe.Offsetof(win.MINMAXINFO{}.PtMinTrackSize), uintptr(unsafe.Pointer(&sz)), unsafe.Sizeof(sz))
		}
		return 0
	case win.WM_CLOSE:
		a.closePanel(p)
		return 0
	case win.WM_DESTROY:
		// Handle both an explicit close and destruction by the owner.
		switch p.kind {
		case panelNetwork:
			a.floatNetwork = nil
		case panelDisk:
			a.floatDisk = nil
		case panelMonitor:
			a.floatMonitor = nil
		case panelFiles:
			a.floatFiles = nil
		}
		p.hwnd = 0
		// A synchronous callback may destroy a window inside paintPanel.
		// Until the deferred swap, p.c holds the main window's canvas.
		if a.renderingPanel != p {
			p.c.close()
		}
		return 0
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		withWindowPaint(hwnd, func(dc win.HDC, _ win.RECT) {
			if p.c.dc != 0 && p != a.renderingPanel {
				if p.redraw && a.ready && !a.hidden && !a.closing && !a.painting && a.renderingPanel == nil && a.modal == nil && p.tab == a.active {
					a.painting = true
					a.paintPanel(p, rect{0, 0, p.c.logical(p.c.w), p.c.logical(p.c.h)})
					a.painting = false
				}
				if p.hwnd != 0 {
					win.BitBlt(dc, 0, 0, p.c.w, p.c.h, p.c.dc, 0, 0, win.SRCCOPY)
				}
			}
		})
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
		if w == 1 /* SIZE_MINIMIZED */ && p.kind.details() && !a.painting {
			p.c.release()
		}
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
		if a.modal == nil && p.tab == a.active && p.kind == panelFiles {
			a.dropPanel(win.HDROP(w), &p.c, p.loc.files)
		} else {
			win.DragFinish(win.HDROP(w))
		}
		return 0
	case win.WM_KEYDOWN:
		if p.kind.details() {
			switch w {
			case win.VK_ESCAPE:
				a.closePanel(p)
			case win.VK_UP:
				p.scrollMetrics(-1)
			case win.VK_DOWN:
				p.scrollMetrics(1)
			case win.VK_PRIOR:
				p.scrollMetrics(-p.metrics.visible)
			case win.VK_NEXT:
				p.scrollMetrics(p.metrics.visible)
			case win.VK_HOME:
				p.scrollMetrics(-p.metrics.total)
			case win.VK_END:
				p.scrollMetrics(p.metrics.total)
			}
			return 0
		}
	case win.WM_MOUSEWHEEL:
		if a.modal == nil && p.tab == a.active && a.renderingPanel == nil {
			if p.kind.details() {
				p.wheel += int(int16(w >> 16))
				p.scrollMetrics(-3 * (p.wheel / 120))
				p.wheel %= 120
				return 0
			}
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
		if p.kind.details() {
			return
		}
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
