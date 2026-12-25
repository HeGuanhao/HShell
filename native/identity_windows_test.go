package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/brand"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func iconSize(t *testing.T, icon win.HICON) int32 {
	t.Helper()
	var info win.ICONINFO
	if icon == 0 || !win.GetIconInfo(icon, &info) {
		return 0
	}
	if info.HbmMask != 0 {
		defer win.DeleteObject(win.HGDIOBJ(info.HbmMask))
	}
	if info.HbmColor == 0 {
		t.Fatal("icon has no color bitmap")
	}
	defer win.DeleteObject(win.HGDIOBJ(info.HbmColor))
	var bmp win.BITMAP
	if win.GetObject(win.HGDIOBJ(info.HbmColor), unsafe.Sizeof(bmp), unsafe.Pointer(&bmp)) == 0 || bmp.BmWidth != bmp.BmHeight {
		t.Fatal("invalid icon bitmap")
	}
	return bmp.BmWidth
}

func TestIdentityIcons(t *testing.T) {
	z := newStudio(t)
	for _, dpi := range []uint32{96, 120, 144, 168, 192} {
		for _, kind := range []uintptr{0, 1, 2} {
			metric := int32(win.SM_CXSMICON)
			if kind == 1 {
				metric = win.SM_CXICON
			}
			want := win.GetSystemMetricsForDpi(metric, dpi)
			h := win.HICON(win.SendMessage(z.hwnd, win.WM_GETICON, kind, uintptr(dpi)))
			if got := iconSize(t, h); got != want || got == 0 {
				t.Errorf("WM_GETICON kind %d @ %d dpi: got %dpx, want %dpx", kind, dpi, got, want)
			}
		}
	}
}

func TestIconLifetime(t *testing.T) {
	var app *desktop
	t.Cleanup(func() {
		if app != nil && app.icons.loaded != nil {
			t.Error("icons retained after unregister")
		}
	})
	z := newStudio(t)
	app = z.desktop
	orig := z.icons.dpi
	defer z.setWindowIcons(orig)
	check := func(dpi uint32) {
		z.setWindowIcons(dpi)
		for _, kind := range []uintptr{iconBig, iconSmall, iconSmall2} {
			got := win.SendMessage(z.hwnd, win.WM_GETICON, kind, 0)
			if got == 0 || got != uintptr(z.windowIcon(kind, dpi)) {
				t.Fatal("missing current DPI icon", dpi, kind)
			}
			if kind != iconSmall2 && got != win.DefWindowProc(z.hwnd, win.WM_GETICON, kind, 0) {
				t.Fatal("missing WM_SETICON", dpi, kind)
			}
		}
	}
	dpis := []uint32{96, 120, 144, 168, 192, 216, 240, 288, 384}
	for _, dpi := range dpis {
		check(dpi)
	}
	before, icons := readFootprint(), len(z.icons.loaded)
	for i := range 900 {
		check(dpis[i%len(dpis)])
	}
	after := readFootprint()
	if len(z.icons.loaded) != icons || after.gdi > before.gdi+1 || after.objects > before.objects+1 {
		t.Fatal("resource growth", before, after)
	}
	for i := range 2000 {
		win.SendMessage(z.hwnd, win.WM_GETICON, iconSmall, uintptr(i))
	}
	if len(z.icons.loaded) > icons+17 {
		t.Fatal("unbounded per-request icon handles")
	}
	t.Logf("900 DPI changes, %d cached icons, GDI %d -> %d, USER %d -> %d", icons, before.gdi, after.gdi, before.objects, after.objects)
}

func TestAboutProcessDetails(t *testing.T) {
	z := newStudio(t)
	file, err := os.Executable()
	if err != nil || z.process.pid != strconv.Itoa(os.Getpid()) || z.process.file != filepath.Base(file) {
		t.Fatal("not the running file and PID", err)
	}
	var title [256]uint16
	user.NewProc("GetWindowTextW").Call(uintptr(z.hwnd), uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
	if readWide(title[:]) != brand.DisplayName {
		t.Fatal("unexpected window title", readWide(title[:]))
	}
	p, err := taskManagerPath()
	if err != nil || !filepath.IsAbs(p) || filepath.Base(p) != "Taskmgr.exe" || !z.canRun(cmdTaskManager) {
		t.Fatal("system Task Manager path", err)
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil || filepath.Dir(p) != dir {
		t.Fatal("not system directory", err)
	}
	z.about()
	for _, dpi := range []int{96, 120, 144, 168, 192} {
		z.process = processIdentity{file: "HShell (1).exe", pid: "4294967295"}
		z.dimensions(860, 570, dpi)
		z.click("copy-pid", false)
		if z.clipboard.s != z.process.pid || !z.showingAbout() || z.updates.checked || z.updates.cancel != nil {
			t.Fatal("copy PID", dpi)
		}
		var copyPID, open rect
		for _, a := range z.areas {
			switch a.id {
			case "copy-pid":
				copyPID = a.rect
			case "open-task-manager":
				open = a.rect
			}
		}
		if z.c.measure(developerLine, 13, normal) > 240 || copyPID.w < z.c.measure("PID "+z.process.pid, 12, normal)+26 || copyPID.right() > open.x || open.w < z.c.measure("打开任务管理器", 13, normal)+10 || open.right() > z.loc.modal.right() {
			t.Errorf("process details overlap at %d dpi, %#v %#v, dev=%d pid=%d open=%d", dpi, copyPID, open, z.c.measure(developerLine, 13, normal), z.c.measure("PID "+z.process.pid, 12, normal)+26, z.c.measure("打开任务管理器", 13, normal)+10)
		}
	}
}

func TestReleaseProcessIcons(t *testing.T) {
	dir := os.Getenv("HSHELL_RELEASE_DIR")
	if dir == "" {
		t.Skip("no release directory")
	}
	exe := filepath.Join(dir, "HShell.exe")
	extract := windows.NewLazySystemDLL("shell32.dll").NewProc("ExtractIconExW")
	// Index 0 is used by shell consumers. The original desktop shortcut
	// requests resource 3 explicitly. Test both from the actual linked PE.
	for _, idx := range []int32{0, -iconResource} {
		var large, small win.HICON
		n, _, _ := extract.Call(uintptr(unsafe.Pointer(wide(exe))), uintptr(idx), uintptr(unsafe.Pointer(&large)), uintptr(unsafe.Pointer(&small)), 1)
		if large != 0 {
			defer win.DestroyIcon(large)
		}
		if small != 0 {
			defer win.DestroyIcon(small)
		}
		l, s := iconSize(t, large), iconSize(t, small)
		if n == 0 || uint32(n) == ^uint32(0) || l < 32 || s < 16 {
			t.Fatal("cannot extract shell icons", idx, n, l, s)
		}
		for _, item := range []struct {
			h    win.HICON
			size int32
		}{{large, l}, {small, s}} {
			var b bitmap
			side := item.size
			if !b.create(0, side, side) {
				t.Fatal("create icon surface")
			}
			defer b.release()
			if !win.DrawIconEx(b.dc, 0, 0, item.h, side, side, 0, 0, 3) {
				t.Fatal("render icon")
			}
			gdi.NewProc("GdiFlush").Call()
			pixels := unsafe.Slice((*uint32)(b.data), side*side)
			want := brand.Render(int(side))
			var solid, matched int
			for i, px := range pixels {
				c := want.NRGBAAt(i%int(side), i/int(side))
				if c.A < 255 {
					continue
				}
				solid++
				if px&0xffffff == uint32(c.R)<<16|uint32(c.G)<<8|uint32(c.B) {
					matched++
				}
			}
			if solid == 0 || matched*100 < solid*96 {
				t.Fatal("unexpected shell icon pixels", idx, side, matched, solid)
			}
		}
		t.Logf("Windows extracted HShell at index %d: %dpx + %dpx", idx, s, l)
	}
}
