package main

import (
	"strings"
	"testing"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/update"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func TestWindowFrameTheme(t *testing.T) {
	z := newStudio(t)
	var contrast win.HIGHCONTRAST
	contrast.CbSize = uint32(unsafe.Sizeof(contrast))
	if !win.SystemParametersInfo(win.SPI_GETHIGHCONTRAST, contrast.CbSize, unsafe.Pointer(&contrast), 0) ||
		contrast.DwFlags&win.HCF_HIGHCONTRASTON != 0 {
		t.Skip("high contrast keeps the system frame")
	}
	menu := z.menuHandle
	itemRect := func(i int) win.RECT {
		t.Helper()
		var r win.RECT
		ok, _, _ := user.NewProc("GetMenuItemRect").Call(uintptr(z.hwnd), uintptr(menu), uintptr(i), uintptr(unsafe.Pointer(&r)))
		if ok == 0 || r.Right <= r.Left || r.Bottom <= r.Top {
			t.Fatal("missing menu bounds", i, r)
		}
		return r
	}
	check := func(dark bool) {
		t.Helper()
		if z.frame.palette != z.panelColors() || (z.frame.brush != 0) != dark || (z.frame.font != 0) != dark ||
			z.menuHandle != menu || win.GetMenuItemCount(menu) != int32(len(groups)+1) {
			t.Fatal("wrong menu state", dark, z.frame)
		}
		var mode uint32
		if windows.DwmGetWindowAttribute(windows.HWND(z.hwnd), windows.DWMWA_USE_IMMERSIVE_DARK_MODE, unsafe.Pointer(&mode), 4) == nil && (mode != 0) != dark {
			t.Fatal("wrong DWM caption mode", mode, dark)
		}
		for i := 0; i <= len(groups); i++ {
			var text [128]uint16
			m := win.MENUITEMINFO{FMask: win.MIIM_FTYPE | win.MIIM_DATA | win.MIIM_STRING | win.MIIM_ID | win.MIIM_SUBMENU,
				DwTypeData: &text[0], Cch: uint32(len(text))}
			m.CbSize = uint32(unsafe.Sizeof(m))
			if !win.GetMenuItemInfo(menu, uint32(i), 1, &m) || (m.FType&win.MFT_OWNERDRAW != 0) != dark ||
				(dark && m.DwItemData != uintptr(i+1)) {
				t.Fatal("menu flags", i, m.FType, m.DwItemData)
			}
			if i == len(groups) {
				if m.FType&win.MFT_RIGHTJUSTIFY == 0 || m.WID != cmdAbout || readWide(text[:]) != z.versionLabel() {
					t.Fatal("lost update link", readWide(text[:]))
				}
				continue
			}
			if m.HSubMenu == 0 || readWide(text[:]) != groups[i].title {
				t.Fatal("lost menu", i, readWide(text[:]))
			}
			if dark {
				_, key, ok := strings.Cut(groups[i].title, "&")
				if !ok || len(key) == 0 {
					t.Fatal("missing mnemonic", i)
				}
				if got := win.SendMessage(z.hwnd, win.WM_MENUCHAR, uintptr(strings.ToLower(key)[0]), uintptr(menu)); got != 2<<16|uintptr(i) {
					t.Fatal("lost menu mnemonic", i, got)
				}
			}
		}
	}
	check(false)
	z.click("home-night", false)
	check(true)
	first := itemRect(0)
	var client win.POINT
	win.ClientToScreen(z.hwnd, &client)
	if client.Y < first.Bottom {
		t.Fatal("toolbar overlaps the menu", first, client)
	}
	hit := func(y int32) uintptr {
		x := (first.Left + first.Right) / 2
		return win.SendMessage(z.hwnd, win.WM_NCHITTEST, 0, uintptr(uint16(x))|uintptr(uint16(y))<<16)
	}
	if hit(first.Bottom-1) != win.HTMENU || hit(client.Y) != win.HTCLIENT {
		t.Fatal("menu/toolbar hit test", hit(first.Bottom-1), hit(client.Y))
	}
	var window win.RECT
	win.GetWindowRect(z.hwnd, &window)
	var frame bitmap
	if !frame.create(z.c.dc, window.Right-window.Left, window.Bottom-window.Top) {
		t.Fatal("missing test bitmap")
	}
	defer frame.release()
	// Ask just this hidden test window to draw its non-client area.
	win.SendMessage(z.hwnd, win.WM_PRINT, uintptr(frame.dc), 2)
	y := (first.Top+first.Bottom)/2 - window.Top
	if got := win.GetPixel(frame.dc, first.Left-window.Left+1, y); got != bgr(darkPanels.rail) {
		t.Fatalf("menu background %#x", got)
	}
	old := itemRect(len(groups))
	z.updates.release = &update.Manifest{Version: "1.6.2"}
	z.refreshVersionLabel()
	check(true)
	if r := itemRect(len(groups)); r.Right-r.Left <= old.Right-old.Left {
		t.Fatal("update label still uses the shorter About width", old, r)
	}
	z.updates.release = nil
	z.refreshVersionLabel()
	if r := itemRect(len(groups)); r != old {
		t.Fatal("About did not recover its original bounds", old, r)
	}
	win.SendMessage(z.hwnd, win.WM_THEMECHANGED, 0, 0)
	z.render()
	check(true)
	z.click("home-day", false)
	check(false)
	if r := itemRect(0); r.Bottom-r.Top != first.Bottom-first.Top {
		t.Fatal("menu height changed after switching themes", first, r)
	}
}

func TestWindowFrameRepeatedSwitches(t *testing.T) {
	z := newStudio(t)
	z.toggleFloating(true)
	z.toggleFloating(false)
	z.render()
	focus := win.GetFocus()
	var before testFootprint
	for i := range 26 {
		z.chooseLighting(i%2 == 0)
		z.render()
		if z.floatMonitor.caption != z.panelColors() || z.floatFiles.caption != z.panelColors() ||
			z.frame.palette != z.panelColors() || win.GetFocus() != focus {
			t.Fatal("caption or focus changed unexpectedly", i)
		}
		if i == 5 {
			before = readFootprint()
		}
	}
	after := readFootprint()
	t.Log("after warm-up", before, "after 20 theme switches", after)
	if after.gdi > before.gdi+2 || after.objects > before.objects+2 {
		t.Fatal("menu resources grew across theme switches")
	}
}
