package main

import (
	"unsafe"

	"github.com/lxn/win"
)

// On Windows 10 keep the native caption and all of its input handling.
// Paint over its non-client surface using the button bounds Windows reports.
type captionBar struct {
	custom bool
	hot    uintptr
}

var getWindowDC = user.NewProc("GetWindowDC")
var getMenuItemRect = user.NewProc("GetMenuItemRect")
var captionProc = user.NewProc("DefWindowProcW")

func (bar *captionBar) message(a *desktop, hwnd win.HWND, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case win.WM_NCMOUSEMOVE:
		hot := w
		if w != win.HTCLOSE && w != win.HTMINBUTTON && w != win.HTMAXBUTTON {
			hot = 0
		}
		if hot == bar.hot {
			return 0, false
		}
		bar.hot = hot
		if hot != 0 {
			tr := win.TRACKMOUSEEVENT{DwFlags: win.TME_LEAVE | win.TME_NONCLIENT, HwndTrack: hwnd}
			tr.CbSize = uint32(unsafe.Sizeof(tr))
			win.TrackMouseEvent(&tr)
		}
	case win.WM_NCMOUSELEAVE:
		bar.hot = 0
	case win.WM_NCPAINT, win.WM_NCACTIVATE, win.WM_SETTEXT, win.WM_SETICON, win.WM_NCLBUTTONDOWN:
	case win.WM_PRINT:
		result := win.DefWindowProc(hwnd, msg, w, l)
		if l&2 != 0 && w != 0 { // PRF_NONCLIENT
			bar.draw(a, hwnd, win.HDC(w))
		}
		return result, true
	default:
		return 0, false
	}
	result := win.DefWindowProc(hwnd, msg, w, l)
	if !bar.custom || !win.IsWindowVisible(hwnd) || win.IsIconic(hwnd) {
		return result, true
	}
	if dc, _, _ := getWindowDC.Call(uintptr(hwnd)); dc != 0 {
		bar.draw(a, hwnd, win.HDC(dc))
		win.ReleaseDC(hwnd, win.HDC(dc))
	}
	return result, true
}

func (bar *captionBar) draw(a *desktop, hwnd win.HWND, dc win.HDC) {
	const wmGetTitleBarInfoEx = 0x033f
	var info struct {
		size    uint32
		title   win.RECT
		state   [6]uint32
		buttons [6]win.RECT
	}
	info.size = uint32(unsafe.Sizeof(info))
	captionProc.Call(uintptr(hwnd), wmGetTitleBarInfoEx, 0, uintptr(unsafe.Pointer(&info)))
	var bounds win.RECT
	if !win.GetWindowRect(hwnd, &bounds) || info.title.Bottom <= info.title.Top {
		return
	}
	saved := win.SaveDC(dc)
	if saved == 0 {
		return
	}
	defer win.RestoreDC(dc, saved)
	dpi := max(96, win.GetDpiForWindow(hwnd))
	c := canvas{dpi: int(dpi)}
	ui := &darkPanels
	top, bottom := int32(0), info.title.Bottom-bounds.Top
	if win.IsZoomed(hwnd) {
		top = info.title.Top - bounds.Top
	}
	width, height := bounds.Right-bounds.Left, bounds.Bottom-bounds.Top
	// With DWM non-client rendering disabled Windows also paints a light
	// sizing frame and a rule under the caption. Exclude the entire menu
	// and client, using their actual bounds at the current DPI and zoom.
	var origin win.POINT
	var client win.RECT
	if !win.ClientToScreen(hwnd, &origin) || !win.GetClientRect(hwnd, &client) {
		return
	}
	x, y := origin.X-bounds.Left, origin.Y-bounds.Top
	if hwnd == a.hwnd && a.menuHandle != 0 {
		var first win.RECT
		if ok, _, _ := getMenuItemRect.Call(uintptr(hwnd), uintptr(a.menuHandle), 0, uintptr(unsafe.Pointer(&first))); ok != 0 {
			bottom = first.Top - bounds.Top
		}
	} else {
		bottom = y
	}
	if bottom <= top || bottom > y || x < 0 || y > height || client.Right <= 0 || client.Bottom <= 0 ||
		win.ExcludeClipRect(dc, x, bottom, x+client.Right, y+client.Bottom) == 0 {
		return
	}
	fill := func(r win.RECT, color ink) {
		dcBrush.Call(uintptr(dc), uintptr(bgr(color)))
		fillRect.Call(uintptr(dc), uintptr(unsafe.Pointer(&r)), uintptr(win.GetStockObject(win.DC_BRUSH)))
	}
	fill(win.RECT{Right: width, Bottom: height}, ui.rail)
	win.SetBkMode(dc, win.TRANSPARENT)
	face := c.makeFont("Segoe MDL2 Assets", 10, normal)
	old := win.SelectObject(dc, win.HGDIOBJ(face))
	right := width
	symbols := [...]string{"", "", "\ue921", "\ue922", "", "\ue8bb"}
	if win.IsZoomed(hwnd) {
		symbols[3] = "\ue923"
	}
	for i, hit := range [...]uintptr{0, 0, win.HTMINBUTTON, win.HTMAXBUTTON, 0, win.HTCLOSE} {
		b := info.buttons[i]
		if hit == 0 || b.Right <= b.Left {
			continue
		}
		r := win.RECT{Left: b.Left - bounds.Left, Right: b.Right - bounds.Left, Top: top, Bottom: bottom}
		right = min(right, r.Left)
		color := ui.text
		if info.state[i]&1 != 0 {
			color = ui.hint
		} else if hit == bar.hot {
			bg := ui.toolHover
			if hit == win.HTCLOSE {
				bg, color = 0xc42b40, white
			}
			fill(r, bg)
		}
		win.SetTextColor(dc, bgr(color))
		win.DrawTextEx(dc, wide(symbols[i]), -1, &r, win.DT_CENTER|win.DT_VCENTER|win.DT_SINGLELINE, nil)
	}
	win.SelectObject(dc, old)
	win.DeleteObject(win.HGDIOBJ(face))
	left, side := c.px(14), win.GetSystemMetricsForDpi(win.SM_CXSMICON, dpi)
	if icon := a.windowIcon(iconSmall, dpi); icon != 0 {
		win.DrawIconEx(dc, left, (top+bottom-side)/2, icon, side, side, 0, 0, win.DI_NORMAL)
		left += side + c.px(6)
	}
	var title [512]uint16
	sendWide.Call(uintptr(hwnd), win.WM_GETTEXT, uintptr(len(title)), uintptr(unsafe.Pointer(&title[0])))
	font := c.makeFont("Microsoft YaHei UI", 12, normal)
	win.SelectObject(dc, win.HGDIOBJ(font))
	win.SetTextColor(dc, bgr(ui.text))
	r := win.RECT{Left: left, Top: top, Right: right - c.px(6), Bottom: bottom}
	win.DrawTextEx(dc, &title[0], -1, &r, win.DT_SINGLELINE|win.DT_VCENTER|win.DT_END_ELLIPSIS|win.DT_NOPREFIX, nil)
	win.SelectObject(dc, old)
	win.DeleteObject(win.HGDIOBJ(font))
}
