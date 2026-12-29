package main

import (
	"fmt"
	"testing"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

// Exercise the owned window's own message procedure, including the second
// click which Windows delivers as WM_LBUTTONDBLCLK rather than WM_LBUTTONDOWN.
func TestDetachedMonitorDetails(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.sample()
	z.wait("first sample", func() bool { return !tab.sampling })
	if tab.stats == nil {
		t.Fatal("no sample", tab.sampleError)
	}
	z.click("detach-monitor", false)
	p := z.floatMonitor
	if p == nil || p.tab != tab {
		t.Fatal("monitor not attached to session")
	}
	var b win.RECT
	win.GetWindowRect(z.hwnd, &b)
	win.SetWindowPos(p.hwnd, 0, b.Left-330, b.Top, 316, 760, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
	z.render()
	for pass := range 10 {
		for _, id := range []string{"disk-io", "network-io"} {
			var l uintptr
			for _, area := range p.areas {
				if area.id == id {
					l = uintptr(uint16(p.c.px(area.x+area.w/2))) | uintptr(uint16(p.c.px(area.y+area.h/2)))<<16
					break
				}
			}
			if l == 0 {
				t.Fatal("missing metric", id)
			}
			win.SendMessage(p.hwnd, win.WM_MOUSEMOVE, 0, l)
			win.SendMessage(p.hwnd, win.WM_PAINT, 0, 0)
			win.SendMessage(p.hwnd, win.WM_LBUTTONDOWN, 1, l)
			win.SendMessage(p.hwnd, win.WM_LBUTTONUP, 0, l)
			if pass%2 == 0 {
				z.render()
			}
			win.SendMessage(p.hwnd, win.WM_LBUTTONDBLCLK, 1, l)
			win.SendMessage(p.hwnd, win.WM_LBUTTONUP, 0, l)
			z.render()
			kind := metricPanelKind(id == "network-io")
			d := z.panels()[kind]
			if z.modal != nil || d == nil || d.kind != kind || d.tab != tab {
				t.Fatal("lost metric detail", id, pass)
			}
			if pass == 0 {
				z.sample()
				z.wait("refresh with details open", func() bool { return !tab.sampling })
			}
			data := *tab.stats
			data.Disks = make([]remote.DiskDevice, 1+pass*12)
			for i := range data.Disks {
				data.Disks[i] = remote.DiskDevice{Name: fmt.Sprintf("vda%d", i), Ready: true, Timing: true, Read: int64(i) << 20}
			}
			tab.stats = &data
			z.render()
			z.clickPanel(d, "device-sort-2")
			z.wheelPanel(d, -120)
			win.SendMessage(d.hwnd, win.WM_CLOSE, 0, 0)
			if z.modal != nil || z.panels()[kind] != nil || z.floatMonitor != p || !tab.online() || z.active != tab || z.renderingPanel != nil || z.painting {
				t.Fatalf("inconsistent state after %s on pass %d", id, pass)
			}
		}
	}
}
