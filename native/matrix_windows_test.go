package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Record an independent counter alongside GetProcessTimes for periodic
// workloads. Compare like-for-like on the same PC, not cycles to seconds.
var queryProcessCycles = windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryProcessCycleTime")

func processCycles(t *testing.T) uint64 {
	t.Helper()
	var cycles uint64
	ok, _, err := queryProcessCycles.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&cycles)))
	if ok == 0 {
		t.Fatal(err)
	}
	return cycles
}

// Fresh test process for each population. Both sides of SSH, the SFTP memory
// fixture and a real Win32 window count towards the process footprint.
func TestWindowsMatrix(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("HSHELL_MATRIX"))
	if n < 1 || n > 50 {
		t.Skip("set HSHELL_MATRIX=1..50")
	}
	z := newStudio(t)
	z.prefs.NoMonitor = true
	z.loadTestAppearance()
	_, first := z.launch()
	z.activate(nil)
	for i := 1; i < n; i++ {
		z.connect(first.p, "", nil)
	}
	z.activate(first)
	z.wait("all ready", func() bool {
		for _, tab := range z.tabs {
			if tab.state == "closed" {
				t.Fatal(tab.msg)
			}
			if !tab.online() || !strings.Contains(tab.term.String(), "终端已就绪") {
				return false
			}
		}
		return true
	})
	z.render()
	// Exercise the real idle message loop so Windows can finish lazy
	// initialization and deliver timers on the hidden desktop window.
	const idleTimer = 912
	if win.SetTimer(z.hwnd, idleTimer, 1000, 0) == 0 {
		t.Fatal("idle timer")
	}
	var msg win.MSG
	var quiet time.Duration
	var idleCycles uint64
	for tick := 0; tick < 5; {
		if z.nextMessage(&msg) <= 0 {
			t.Fatal("message loop stopped")
		}
		if msg.Message == win.WM_TIMER && msg.WParam == idleTimer {
			tick++
			if tick == 2 {
				z.metric(fmt.Sprintf("idle n=%d", n))
				quiet = processCPU(t, windows.CurrentProcess())
				idleCycles = processCycles(t)
			}
			continue
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
	win.KillTimer(z.hwnd, idleTimer)
	t.Logf("n=%d idleCPU3s=%s cycles=%d", n, processCPU(t, windows.CurrentProcess())-quiet, processCycles(t)-idleCycles)
	setup := time.Now()
	xferCPU := processCPU(t, windows.CurrentProcess())
	xferCycles := processCycles(t)
	dir := t.TempDir()
	sample := bytes.Repeat([]byte("测试数据\x00"), 1024)
	for i, tab := range z.tabs {
		local := filepath.Join(dir, fmt.Sprintf("src-%d.dat", i))
		if err := os.WriteFile(local, sample, 0600); err != nil {
			t.Fatal(err)
		}
		if err := z.remote.Upload(tab.id, "/home/demo", local); err != nil {
			t.Fatal(err)
		}
	}
	wait := func() {
		z.wait("transfers", func() bool {
			if len(z.transfers) < n {
				return false
			}
			for _, v := range z.transfers {
				if v.busy() {
					return false
				}
				if v.State != "done" {
					t.Fatal(v.State, v.Message)
				}
			}
			return true
		})
	}
	wait()
	z.transfers = nil
	for i, tab := range z.tabs {
		if err := z.remote.Download(tab.id, fmt.Sprintf("/home/demo/src-%d.dat", i), filepath.Join(dir, fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	wait()
	for i := range n {
		b, err := os.ReadFile(filepath.Join(dir, fmt.Sprint(i)))
		if err != nil || !bytes.Equal(b, sample) {
			t.Fatal("round trip", i, err)
		}
	}
	t.Logf("n=%d fileCPU=%s fileTime=%s cycles=%d", n, processCPU(t, windows.CurrentProcess())-xferCPU, time.Since(setup), processCycles(t)-xferCycles)
	z.metric("roundtrip")
	// Post an echo while all other tabs produce a fixed number of bytes.
	cpu := processCPU(t, windows.CurrentProcess())
	started := time.Now()
	var echo, switches, paint []time.Duration
	line := strings.Repeat("a", 94) + "中文好\r\n"
	block := strings.Repeat(line, 1200)
	for round := range 4 {
		marker := fmt.Sprintf("HS-END-%d", round)
		producers := z.tabs[min(1, n-1):]
		failed := make(chan error, n)
		for _, tab := range producers {
			go func() { failed <- z.remote.Input(tab.id, block+marker+"\r\n") }()
		}
		time.Sleep(14 * time.Millisecond)
		tick := time.Now()
		z.activate(z.tabs[len(z.tabs)-1])
		z.activate(first)
		switches = append(switches, time.Since(tick))
		tick = time.Now()
		z.render()
		paint = append(paint, time.Since(tick))
		req := fmt.Sprintf("回显-%d", round)
		tick = time.Now()
		first.term.SendText(req + "\r\n")
		z.wait("foreground echo", func() bool { return strings.Contains(first.term.String(), req) })
		echo = append(echo, time.Since(tick))
		for _, tab := range producers {
			z.wait("output tail", func() bool { return strings.Contains(tab.term.String(), marker) })
		}
		for range producers {
			if err := <-failed; err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("n=%d CPU=%s elapsed=%s maxEcho=%s maxSwitchPair=%s maxRender=%s", n, processCPU(t, windows.CurrentProcess())-cpu, time.Since(started), slices.Max(echo), slices.Max(switches), slices.Max(paint))
	z.metric("history")
	z.sustainedOutput(first)
	z.metric("sustained")
	for len(z.tabs) > 0 {
		z.closeTab(z.tabs[len(z.tabs)-1], false)
	}
	z.render()
	z.settle()
	z.metric("closed")
}

func TestHistoryMemory(t *testing.T) {
	if os.Getenv("HSHELL_MEMTEST") != "1" {
		t.Skip("component measurement")
	}
	for _, pair := range [][2]int{{1, 1000}, {10, 1000}, {20, 1000}, {1, 5000}} {
		n, lines := pair[0], pair[1]
		measure := func() float64 { runtime.GC(); return readFootprint().heap }
		block := []byte(strings.Repeat(strings.Repeat("a", 100)+"\r\n", lines+24))
		var tabs []*sessionTab
		base := measure()
		for range n {
			tabs = append(tabs, newSession(blank(), 120, 24, lines))
		}
		idle := measure()
		for _, tab := range tabs {
			_, _ = tab.term.Write(block)
			if tab.term.ScrollbackLen() != lines {
				t.Fatal("missing history")
			}
		}
		full := measure()
		runtime.KeepAlive(block)
		t.Logf("n=%d lines=%d idle=%.2f MiB full=%.2f MiB", n, lines, idle-base, full-base)
		for _, tab := range tabs {
			tab.close()
		}
		runtime.KeepAlive(tabs)
	}
}

// The one-session case interleaves bulk output with input on the same
// PTY. A single output dispatch can parse the complete echo AND scroll it
// out of the viewport. Only accept this run's exact numbered marker.
func recentMatrixEcho(tab *sessionTab, marker string) bool {
	sb := tab.term.Scrollback()
	for i, end := sb.Len()-1, max(0, sb.Len()-256); i >= end; i-- {
		line := sb.Line(i)
		if len(line) != 0 && line[0].Content == "<" && line.String() == marker {
			return true
		}
	}
	return false
}

func TestSingleSessionScrolledEcho(t *testing.T) {
	if os.Getenv("HSHELL_UI_TEST") != "1" {
		t.Skip("needs a desktop")
	}
	z := newStudio(t)
	z.prefs.NoMonitor = true
	_, tab := z.launch()
	const marker, tail = "<回显031>", "AFTER-MATRIX-ECHO"
	burst := "\r\n" + marker + "\r\n" + strings.Repeat("\x1b[32m"+strings.Repeat("q", 94)+"中文好\x1b[0m\r\n", 120) + tail
	tab.term.SendText(burst)
	z.wait("entire burst", func() bool { return strings.Contains(tab.term.String(), tail) })
	if strings.Contains(tab.term.String(), marker) || !recentMatrixEcho(tab, marker) || recentMatrixEcho(tab, "<回显032>") {
		t.Fatal("cannot distinguish a scrolled echo from a missing one")
	}
}

// All background clients (or the single foreground client) each receive
// 80 batches of 120 lines.
// Periodic foreground actions are driven by the Win32 test thread. Echo
// measures terminal input to parsed text, not physical key-to-glass latency.
func (z *studio) sustainedOutput(first *sessionTab) {
	t := z.t
	const batches = 80
	chunk := strings.Repeat("\x1b[32m"+strings.Repeat("q", 94)+"中文好\x1b[0m\r\n", 120)
	tail := "ALL-BATCHES-RECEIVED"
	n := len(z.tabs)
	producers := z.tabs[min(n-1, 1):]
	failures := make(chan error, len(producers))
	clock := time.Now()
	cpu := processCPU(t, windows.CurrentProcess())
	cycles := processCycles(t)
	for _, tab := range producers {
		go func() {
			// Stagger the streams to reduce (but not eliminate) overlap.
			if n == 1 {
				time.Sleep(50 * time.Millisecond)
			}
			ticks := time.NewTicker(125 * time.Millisecond)
			defer ticks.Stop()
			for range batches {
				<-ticks.C
				if err := z.remote.Input(tab.id, chunk); err != nil {
					failures <- err
					return
				}
			}
			failures <- z.remote.Input(tab.id, tail+"\r\n")
		}()
	}
	var echo, pane, paint []time.Duration
	ticks := time.NewTicker(250 * time.Millisecond)
	defer ticks.Stop()
	for time.Since(clock) < 10*time.Second {
		select {
		case fn := <-z.work:
			fn()
		case <-ticks.C:
			now := time.Now()
			z.activate(producers[len(echo)%len(producers)])
			z.activate(first)
			pane = append(pane, time.Since(now))
			now = time.Now()
			z.render()
			paint = append(paint, time.Since(now))
			req := fmt.Sprintf("<回显%03d>", len(echo))
			now = time.Now()
			first.term.SendText(req + "\r\n")
			z.wait("sustained foreground echo", func() bool {
				if strings.Contains(first.term.String(), req) {
					return true
				}
				if n == 1 && time.Since(now) >= 30*time.Millisecond && recentMatrixEcho(first, req) {
					t.Logf("confirmed %s in scrollback after a burst", req)
					return true
				}
				return false
			})
			echo = append(echo, time.Since(now))
		}
	}
	for _, tab := range producers {
		z.wait("sustained output tail", func() bool { return strings.Contains(tab.term.String(), tail) })
	}
	for range producers {
		if err := <-failures; err != nil {
			t.Fatal(err)
		}
	}
	if len(echo) == 0 {
		t.Fatal("missing foreground actions")
	}
	slices.Sort(echo)
	t.Logf("continuous streams=%d bytes=%d samples=%d elapsed=%s cpu=%s p50=%s p95=%s maxEcho=%s maxSwitchPair=%s maxRender=%s cycles=%d", len(producers), len(producers)*batches*len(chunk), len(echo), time.Since(clock), processCPU(t, windows.CurrentProcess())-cpu, echo[len(echo)/2], echo[(len(echo)*95-1)/100], slices.Max(echo), slices.Max(pane), slices.Max(paint), processCycles(t)-cycles)
}
