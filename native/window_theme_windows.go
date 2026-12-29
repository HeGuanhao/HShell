package main

import (
	"strings"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Prefer DWM's per-window caption color. On older Windows a dark caption
// alone is black, so let the window paint the same rail as the menu.
func (bar *captionBar) style(hwnd win.HWND, ui *panelPalette) bool {
	var contrast win.HIGHCONTRAST
	contrast.CbSize = uint32(unsafe.Sizeof(contrast))
	dark := ui == &darkPanels && win.SystemParametersInfo(win.SPI_GETHIGHCONTRAST, contrast.CbSize, unsafe.Pointer(&contrast), 0) &&
		contrast.DwFlags&win.HCF_HIGHCONTRASTON == 0
	const systemColor = ^uint32(0)
	mode, bg, fg := uint32(0), systemColor, systemColor
	if dark {
		mode, bg, fg = 1, uint32(bgr(ui.rail)), uint32(bgr(ui.text))
	}
	set := func(attr, value uint32) bool {
		return windows.DwmSetWindowAttribute(windows.HWND(hwnd), attr, unsafe.Pointer(&value), uint32(unsafe.Sizeof(value))) == nil
	}
	set(windows.DWMWA_USE_IMMERSIVE_DARK_MODE, mode)
	native := set(windows.DWMWA_CAPTION_COLOR, bg)
	if native {
		set(windows.DWMWA_TEXT_COLOR, fg)
		set(windows.DWMWA_BORDER_COLOR, bg)
	}
	custom := dark && !native
	if bar.custom != custom {
		*bar = captionBar{custom: custom}
		const useWindowStyle, disabled = 0, 1
		if custom {
			bar.custom = set(windows.DWMWA_NCRENDERING_POLICY, disabled)
		} else {
			set(windows.DWMWA_NCRENDERING_POLICY, useWindowStyle)
		}
		win.RedrawWindow(hwnd, nil, 0, win.RDW_FRAME|win.RDW_INVALIDATE)
	}
	return dark
}

type windowFrame struct {
	palette *panelPalette
	brush   win.HBRUSH
	font    win.HFONT
	dpi     int
}

func (f *windowFrame) release() {
	if f.brush != 0 {
		win.DeleteObject(win.HGDIOBJ(f.brush))
		f.brush = 0
	}
	if f.font != 0 {
		win.DeleteObject(win.HGDIOBJ(f.font))
		f.font = 0
	}
}

func (a *desktop) styleFrame() {
	ui := a.panelColors()
	if !a.ready || a.closing || a.frame.palette == ui {
		return
	}
	a.frame.palette = ui
	dark := a.captionBar.style(a.hwnd, ui)
	if a.menuHandle == 0 || !dark && a.frame.brush == 0 {
		return
	}
	next := windowFrame{palette: ui, dpi: int(a.icons.dpi)}
	if dark {
		handle, _, _ := gdi.NewProc("CreateSolidBrush").Call(uintptr(bgr(ui.rail)))
		next.brush = win.HBRUSH(handle)
		next.font = (&canvas{dpi: next.dpi}).makeFont("Microsoft YaHei UI", 13, normal)
		if next.brush == 0 || next.font == 0 {
			next.release()
		}
	}
	// Only the top row is owner-drawn. Keep native popup menus, command IDs,
	// labels (including accessibility text), checked states and accelerators.
	if !setMenuBarStyle(a.menuHandle, next.brush) {
		setMenuBarStyle(a.menuHandle, a.frame.brush)
		next.release()
		return
	}
	a.frame.release()
	a.frame = next
	win.DrawMenuBar(a.hwnd)
}

func setMenuBarStyle(menu win.HMENU, brush win.HBRUSH) bool {
	for i := 0; i <= len(groups); i++ {
		// Clear the cached menu item dimensions on DPI and theme changes.
		m := win.MENUITEMINFO{FMask: win.MIIM_FTYPE | win.MIIM_DATA | win.MIIM_BITMAP}
		m.CbSize = uint32(unsafe.Sizeof(m))
		if i == len(groups) {
			m.FType = win.MFT_RIGHTJUSTIFY
		}
		if brush != 0 {
			m.FType |= win.MFT_OWNERDRAW
			m.DwItemData = uintptr(i + 1) // Never give Windows a retained Go pointer.
		}
		if !win.SetMenuItemInfo(menu, uint32(i), true, &m) {
			return false
		}
	}
	info := win.MENUINFO{FMask: win.MIM_BACKGROUND, HbrBack: brush}
	info.CbSize = uint32(unsafe.Sizeof(info))
	return win.SetMenuInfo(menu, &info)
}

func (a *desktop) menuBarText(data uintptr) string {
	if data == uintptr(len(groups)+1) {
		return a.versionLabel()
	}
	if data > 0 && data <= uintptr(len(groups)) {
		return groups[data-1].title
	}
	return ""
}

func (a *desktop) menuBarMessage(msg uint32, w, l uintptr) (uintptr, bool) {
	if a.frame.brush == 0 || l == 0 || (msg != win.WM_MENUCHAR && w != 0) {
		return 0, false
	}
	const odtMenu = 1
	switch msg {
	case win.WM_MENUCHAR:
		if win.HMENU(l) == a.menuHandle {
			for i, g := range groups {
				_, key, ok := strings.Cut(g.title, "&")
				if ok && len(key) > 0 && strings.EqualFold(key[:1], string(rune(uint16(w)))) {
					return 2<<16 | uintptr(i), true // MNC_EXECUTE
				}
			}
		}
	case win.WM_MEASUREITEM:
		var m win.MEASUREITEMSTRUCT
		moveMemory.Call(uintptr(unsafe.Pointer(&m)), l, unsafe.Sizeof(m))
		text := a.menuBarText(m.ItemData)
		if m.CtlType != odtMenu || text == "" {
			return 0, false
		}
		dc := win.GetDC(a.hwnd)
		if dc == 0 {
			return 0, false
		}
		var box win.RECT
		old := win.SelectObject(dc, win.HGDIOBJ(a.frame.font))
		win.DrawTextEx(dc, wide(text), -1, &box, win.DT_SINGLELINE|win.DT_CALCRECT, nil)
		win.SelectObject(dc, old)
		win.ReleaseDC(a.hwnd, dc)
		// Keep the native menu height when switching back and forth. The
		// system includes the separator pixel in SM_CYMENU.
		height := win.GetSystemMetricsForDpi(win.SM_CYMENU, uint32(a.frame.dpi)) - 1
		if height < 1 {
			height = max(1, box.Bottom)
		}
		size := win.SIZE{CX: box.Right + int32(8*a.frame.dpi/96), CY: height}
		moveMemory.Call(l+unsafe.Offsetof(m.ItemWidth), uintptr(unsafe.Pointer(&size)), unsafe.Sizeof(size))
		return 1, true
	case win.WM_DRAWITEM:
		var d win.DRAWITEMSTRUCT
		moveMemory.Call(uintptr(unsafe.Pointer(&d)), l, unsafe.Sizeof(d))
		text := a.menuBarText(d.ItemData)
		if d.CtlType != odtMenu || win.HMENU(d.HwndItem) != a.menuHandle || d.HDC == 0 || text == "" {
			return 0, false
		}
		saved := win.SaveDC(d.HDC)
		if saved == 0 {
			return 0, false
		}
		defer win.RestoreDC(d.HDC, saved)
		// Win32 ODS flags (the bindings use different values for these).
		const selected, disabled, hot, noAccel = 0x01, 0x06, 0x40, 0x100
		ui := &darkPanels
		bg, fg := ui.rail, ui.text
		switch {
		case d.ItemState&disabled != 0:
			fg = ui.dim
		case d.ItemState&selected != 0:
			bg, fg = ui.selected, white
		case d.ItemState&hot != 0:
			bg, fg = ui.toolHover, ui.blue
		}
		dcBrush.Call(uintptr(d.HDC), uintptr(bgr(bg)))
		fillRect.Call(uintptr(d.HDC), uintptr(unsafe.Pointer(&d.RcItem)), uintptr(win.GetStockObject(win.DC_BRUSH)))
		flags := uint32(win.DT_SINGLELINE | win.DT_CENTER | win.DT_VCENTER)
		if d.ItemState&noAccel != 0 {
			flags |= win.DT_HIDEPREFIX
		}
		win.SelectObject(d.HDC, win.HGDIOBJ(a.frame.font))
		win.SetBkMode(d.HDC, win.TRANSPARENT)
		win.SetTextColor(d.HDC, bgr(fg))
		win.DrawTextEx(d.HDC, wide(text), -1, &d.RcItem, flags, nil)
		return 1, true
	}
	return 0, false
}
