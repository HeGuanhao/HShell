package main

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Timings are diagnostic. Never compare absolute durations across machines.
func TestTerminalPaintCost(t *testing.T) {
	if os.Getenv("HSHELL_PAINT_BENCH") != "1" {
		t.Skip("optional Win32 paint measurement")
	}
	z := newStudio(t)
	tab := newSession(blank(), 120, 24, 1000)
	defer tab.close()
	z.active = tab
	z.prepareFonts()
	const text = "demo@node:~$ kubectl get pods -n prod | grep 'api' && echo $HOME\r\n[INFO]  2026-12-26 10:21:48  服务已启动  status=OK  id=Ol1I0  host=192.0.2.8\r\n[WARN]  worker-2 retrying after timeout   ERROR: failed to read /var/log/app.log\r\n"
	z.feed(tab, []byte(strings.Repeat(text, 20)))
	if os.Getenv("HSHELL_PAINT_HISTORY") == "1" {
		tab.term.SetScrollOffset(24)
	}
	flush := gdi.NewProc("GdiFlush")
	r := rect{0, 0, 1110, 576}
	mode := os.Getenv("HSHELL_PAINT_MODE")
	z.prefs.CommandColors = mode != ""
	z.prefs.StatusColors = mode != ""
	draw := func() {
		if mode == "dirty" {
			tab.invalidateColors()
		}
		p := schemes[z.prefs.Theme]
		z.c.fill(r, p.bg)
		z.drawCells(tab, p, r)
	}
	for range 12 {
		draw()
	}
	flush.Call()
	const n = 200
	for j := 0; j < 5; j++ {
		runtime.GC()
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		start := time.Now()
		for range n {
			draw()
		}
		flush.Call()
		d := time.Since(start)
		runtime.ReadMemStats(&b)
		t.Logf("120x24 run %d  %v/frame  %d B/frame  %d allocs/frame", j+1, d/n, (b.TotalAlloc-a.TotalAlloc)/n, (b.Mallocs-a.Mallocs)/n)
	}
}
