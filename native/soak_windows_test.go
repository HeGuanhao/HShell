package main

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Drive actual Windows timers and the normal desktop callback, with a hidden
// test window. The test itself only repaints when the app invalidates its
// backing surface. The loopback server runs in this same process.
func TestSoak(t *testing.T) {
	seconds, _ := strconv.Atoi(os.Getenv("HSHELL_SOAK_SECONDS"))
	if seconds < 20 {
		t.Skip("set HSHELL_SOAK_SECONDS to 20 or more")
	}
	z := newStudio(t)
	z.loadTestAppearance()
	_, tab := z.launch()
	// Long soak tests exercise the user's "never" preference. The default
	// 30-minute deadline has its own wall-clock test.
	if seconds >= 30*60 {
		z.command(cmdIdleBase + len(idleMinutes) - 1)
	}
	floating := os.Getenv("HSHELL_TEST_FLOATING") == "1"
	if floating {
		z.command(cmdFloatMonitor)
		z.command(cmdFloatFiles)
		z.openMetrics(tab, true)
		z.openMetrics(tab, false)
		z.render()
		if z.floatFiles == nil || z.floatMonitor == nil || z.floatNetwork == nil || z.floatDisk == nil || z.modal != nil {
			t.Fatal("missing floating panels")
		}
	}
	z.queueSample(1)
	check := uint32(min(60000, seconds*1000/4))
	const checkpoint = 901
	if win.SetTimer(z.hwnd, checkpoint, check, 0) == 0 {
		t.Fatal("timer")
	}
	defer win.KillTimer(z.hwnd, checkpoint)
	initial := processCPU(t, windows.CurrentProcess())
	start := time.Now()
	phase := 0
	var samples int
	msg := &z.message
	var base testFootprint
	hidden := false
	since := time.Time{}
	for {
		if z.nextMessage() <= 0 {
			t.Fatal("message loop stopped")
		}
		if msg.Message == win.WM_TIMER && msg.WParam == checkpoint {
			phase++
			duration := time.Since(start)
			elapsed := duration.Round(time.Second)
			cpu := processCPU(t, windows.CurrentProcess()) - initial
			fp := readFootprint()
			t.Logf("after %s cpu=%v samples=%d tray=%t %s", elapsed, cpu, samples, hidden, fp)
			if phase == 1 {
				base = fp
			}
			if fp.gdi > base.gdi+6 || fp.handles > base.handles+30 || fp.goroutines > base.goroutines+12 || fp.heap > base.heap+14 {
				t.Fatalf("unexpected resource growth: %s", fp)
			}
			if !tab.online() || tab.stats == nil || len(tab.traffic) > monitorPoints || len(tab.diskTraffic) > monitorPoints || z.remote.Count() != 1 {
				t.Fatalf("session lost: %s %s", tab.msg, tab.sampleError)
			}
			if floating {
				for kind, p := range z.panels() {
					if p == nil || (p.c.dc == 0) != hidden || p.tab != tab {
						t.Fatal("incorrect floating surface lifecycle", kind)
					}
					if !hidden && p.kind.details() && p.metrics.view.stats != tab.stats {
						t.Fatal("stale device table", kind)
					}
				}
			}
			if elapsed >= time.Duration(seconds)*time.Second {
				if samples < 2 {
					t.Fatal("missing monitor timer")
				}
				break
			}
			if phase%5 == 3 {
				z.visibility(false)
				hidden = true
				since = time.Now()
			} else if hidden {
				if time.Since(since) < time.Second {
					t.Fatal("invalid tray interval")
				}
				z.visibility(true)
				z.dimensions(1364, 821, 96)
				hidden = false
			}
			continue
		}
		if msg.Message == win.WM_TIMER && msg.WParam == sampleTimer {
			if hidden && time.Since(since) > time.Second {
				t.Fatal("sample timer fired during tray interval")
			}
			samples++
		}
		win.TranslateMessage(msg)
		win.DispatchMessage(msg)
		if !hidden && msg.Message == wmWork && tab.online() && !tab.sampling {
			z.render()
		}
	}
}
