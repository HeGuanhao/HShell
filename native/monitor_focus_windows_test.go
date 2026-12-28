package main

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/lxn/win"
)

// Send input to the hidden fixture only. Never reposition the system mouse
// or bring either window to the foreground on the user's desktop.
func TestDetachedMonitorFocus(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.pointer(win.WM_LBUTTONDOWN, 40, 60)
	z.pointer(win.WM_MOUSEMOVE, 65, 70)
	z.render()
	panel := z.floatMonitor
	if panel == nil || panel.tab != tab {
		t.Fatal("drag did not detach the active monitor")
	}
	z.queueSample(1)
	change := func(monitor bool) {
		t.Helper()
		from, to := panel.hwnd, z.hwnd
		x, y := z.c.px(z.loc.term.x+65), z.c.px(z.loc.term.y+55)
		if monitor {
			from, to = to, from
			x, y = panel.c.px(12), panel.c.px(65)
		}
		point := uintptr(uint16(x)) | uintptr(uint16(y))<<16
		win.SendMessage(from, win.WM_MOUSELEAVE, 0, 0)
		win.SendMessage(from, win.WM_ACTIVATE, 0, uintptr(to))
		win.SendMessage(to, win.WM_ACTIVATE, 1, uintptr(from))
		win.SendMessage(to, win.WM_MOUSEMOVE, 0, point)
		win.SendMessage(to, win.WM_LBUTTONDOWN, 1, point)
		win.SendMessage(to, win.WM_LBUTTONUP, 0, point)
		z.render()
		if win.GetFocus() != to || z.active != tab || !tab.online() || z.floatMonitor != panel ||
			panel.tab != tab || !z.canSample() || z.painting || z.renderingPanel != nil || z.modal != nil {
			t.Fatalf("lost focus or session after monitor=%t focus=%v want=%v", monitor, win.GetFocus(), to)
		}
	}
	seconds, _ := strconv.Atoi(os.Getenv("HSHELL_FOCUS_SECONDS"))
	if seconds > 0 {
		const tick = 908
		if win.SetTimer(z.hwnd, tick, uint32(min(30000, seconds*1000)), 0) == 0 {
			t.Fatal("checkpoint timer")
		}
		defer win.KillTimer(z.hwnd, tick)
		for _, monitor := range []bool{true, false} {
			change(monitor)
			focus := win.GetFocus()
			start := time.Now()
			samples := 0
			for time.Since(start) < time.Duration(seconds)*time.Second {
				if z.nextMessage() <= 0 {
					t.Fatal("message loop stopped")
				}
				msg := &z.message
				if msg.Message == win.WM_TIMER && msg.WParam == tick {
					t.Logf("monitor focus=%t elapsed=%v samples=%d %s", monitor, time.Since(start).Round(time.Second), samples, readFootprint())
					if win.GetFocus() != focus || !tab.online() || !z.canSample() || z.floatMonitor != panel {
						t.Fatalf("focus=%v want=%v session=%q canSample=%t samePanel=%t hidden=%t closing=%t",
							win.GetFocus(), focus, tab.state, z.canSample(), z.floatMonitor == panel, z.hidden, z.closing)
					}
					continue
				}
				if msg.Message == win.WM_TIMER && msg.WParam == sampleTimer {
					samples++
				}
				win.TranslateMessage(msg)
				win.DispatchMessage(msg)
				if msg.Message == wmWork && !tab.sampling {
					z.render()
				}
			}
			if seconds >= 10 && (samples < 2 || tab.stats == nil) {
				t.Fatal("monitor sampling stopped")
			}
		}
	}
	for i := range 40 {
		change(i%2 == 0)
	}
}
