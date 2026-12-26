package main

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// testFootprint includes the in-process loopback server as well as the
// desktop and test runtime. Use the packaged process for home screen numbers.
type testFootprint struct {
	heap, private, ws     float64
	goroutines, threads   int
	gdi, objects, handles uint32
}

func readFootprint() testFootprint {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	m := processFootprint(windows.CurrentProcess())
	m.heap = float64(ms.HeapAlloc) / (1 << 20)
	m.goroutines = runtime.NumGoroutine()
	m.threads, _ = runtime.ThreadCreateProfile(nil)
	return m
}
func processFootprint(h windows.Handle) testFootprint {
	proc := uintptr(h)
	counts := user.NewProc("GetGuiResources")
	g, _, _ := counts.Call(proc, 0)
	u, _, _ := counts.Call(proc, 1)
	var handles uint32
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	kernel.NewProc("GetProcessHandleCount").Call(proc, uintptr(unsafe.Pointer(&handles)))
	pm := struct {
		size, faults                                                              uint32
		peak, ws, peakPaged, paged, peakNon, non, pageFile, peakPageFile, private uintptr
	}{}
	pm.size = uint32(unsafe.Sizeof(pm))
	kernel.NewProc("K32GetProcessMemoryInfo").Call(proc, uintptr(unsafe.Pointer(&pm)), uintptr(pm.size))
	return testFootprint{private: float64(pm.private) / (1 << 20), ws: float64(pm.ws) / (1 << 20), gdi: uint32(g), objects: uint32(u), handles: handles}
}
func (m testFootprint) String() string {
	sys := fmt.Sprintf("commit=%.2f MiB working-set=%.2f MiB GDI=%d USER=%d handles=%d", m.private, m.ws, m.gdi, m.objects, m.handles)
	if m.goroutines == 0 {
		return sys
	}
	return fmt.Sprintf("heap=%.2f MiB goroutines=%d threads=%d %s", m.heap, m.goroutines, m.threads, sys)
}
func (z *studio) drain() {
	for {
		select {
		case fn := <-z.work:
			fn()
		default:
			// The real application dispatches messages for every window on
			// this thread. Filtering by wmWork alone leaves messages from
			// Windows text input and helper windows queued across iterations.
			// Timers and paints are driven explicitly by the test.
			const posted = 0x0008 << 16 // QS_POSTMESSAGE
			var msg win.MSG
			for win.PeekMessage(&msg, 0, 0, 0, win.PM_REMOVE|posted) {
				win.TranslateMessage(&msg)
				win.DispatchMessage(&msg)
			}
			return
		}
	}
}
func (z *studio) metric(label string) testFootprint {
	z.drain()
	runtime.GC()
	m := readFootprint()
	z.t.Logf("%s %s", label, m.String())
	return m
}

// Each opt-in iteration performs SSH, SFTP and monitor I/O against a
// loopback service with no external credentials.
func TestSessionChurn(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("HSHELL_CYCLES"))
	if n < 1 {
		t.Skip("set HSHELL_CYCLES to a positive integer")
	}
	z := newStudio(t)
	z.loadTestAppearance()
	t.Logf("pid=%d GOMAXPROCS=%d", os.Getpid(), runtime.GOMAXPROCS(0))
	z.metric("home")
	srv, tab := z.launch()
	z.metric("active")
	z.closeTab(tab, false)
	z.render()
	p := z.profiles[0]
	var base testFootprint
	var cycle int
	defer func() {
		if t.Failed() && z.active != nil && z.active.term != nil {
			t.Logf("cycle=%d output=%q pending=%d history=%q", cycle, z.active.term.String(), len(z.work), z.active.history.lines)
		}
	}()
	start := time.Now()
	for i := range n {
		cycle = i + 1
		z.connect(p, "", nil)
		tab := z.active
		z.render()
		z.wait("online", func() bool {
			return tab.online() && z.files.list.Path != "" && strings.Contains(tab.term.String(), "终端已就绪")
		})
		z.sample()
		z.wait("metrics", func() bool { return !tab.sampling })
		if tab.stats == nil {
			t.Fatalf("sample error: %s", tab.sampleError)
		}
		z.render()
		z.settings()
		z.render()
		z.dismiss()
		z.manager()
		z.render()
		z.dismiss()
		z.render()
		const cmd = "echo 你好"
		z.set("command", cmd)
		if got := z.value("command"); got != cmd {
			t.Fatalf("command field returned %q at cycle %d", got, cycle)
		}
		z.sendCommand()
		if len(tab.history.lines) != 1 || tab.history.lines[0] != cmd {
			t.Fatalf("command not sent at cycle %d", cycle)
		}
		select {
		case got := <-srv.Inputs:
			if got != cmd+"\r" {
				t.Fatalf("SSH server read %q at cycle %d", got, cycle)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("SSH server missing input at cycle %d", cycle)
		}
		z.wait("echo", func() bool { return strings.Contains(tab.term.String(), cmd) })
		switch i % 4 {
		case 0:
			srv.Drop()
			z.wait("dropped", func() bool { return tab.state == "closed" })
		case 1:
			tab.term.SendText("\x04")
			z.wait("EOF", func() bool { return tab.state == "closed" })
			select {
			case got := <-srv.Inputs:
				if got != "\x04" {
					t.Fatalf("SSH server read %q on EOF at cycle %d", got, cycle)
				}
			default:
				t.Fatalf("SSH server missing EOF at cycle %d", cycle)
			}
		case 2:
			z.activate(nil)
			z.render()
			z.activate(tab)
			z.wait("refresh", func() bool { return !z.files.loading })
		}
		z.closeTab(tab, false)
		z.render()
		if i == min(4, n-1) {
			// The native input subsystem and other Windows components can
			// finish initializing asynchronously, even after the first SSH
			// session is closed. Sample them without opening more sessions.
			z.settle()
			z.metric("after idle warm-up")
		}
		// Run the complete mix of actions before measuring steady state.
		// Go may grow its pool of OS threads under load. Log early samples too.
		if cycle == min(n, 50, max(5, n/2)) {
			base = z.metric("warm")
			t.Logf("warm handle types %v", handleHistogram())
		}
		if (i+1)%50 == 0 || i < 49 && (i+1)%10 == 0 {
			z.metric(fmt.Sprint("cycle=", i+1))
			if cycle%250 == 0 {
				t.Logf("cycle=%d handle types %v", cycle, handleHistogram())
			}
		}
		z.drain()
	}
	for end := time.Now().Add(2 * time.Second); z.remote.Count() > 0 && time.Now().Before(end); {
		z.drain()
		runtime.Gosched()
	}
	if z.remote.Count() != 0 {
		t.Fatal("SSH sessions still alive")
	}
	final := z.metric("finished")
	t.Logf("final handle types %v", handleHistogram())
	if final.goroutines > base.goroutines+10 || final.gdi > base.gdi+4 || final.objects > base.objects+4 || final.handles > base.handles+24 || final.heap > base.heap+12 {
		t.Fatalf("unexpected resource growth: warm %s, final %s", base, final)
	}
	t.Logf("%d cycles completed in %v", n, time.Since(start).Round(time.Millisecond))
}

func TestContinuousOutput(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("HSHELL_BATCHES"))
	if n < 1 {
		t.Skip("set HSHELL_BATCHES to a positive integer")
	}
	z := newStudio(t)
	z.loadTestAppearance()
	_, tab := z.launch()
	start := time.Now()
	last := start
	var base testFootprint
	for i := range n {
		marker := fmt.Sprintf("END-%d", i)
		tab.term.SendText("\x1b[99~")
		z.wait("bulk output", func() bool {
			if time.Since(last) >= 25*time.Millisecond && !z.hidden {
				z.render()
				last = time.Now()
			}
			if tab.term == nil || tab.state != "online" {
				t.Fatalf("output interrupted: %s", tab.msg)
			}
			return strings.Contains(tab.term.String(), "4095-终端")
		})
		tab.term.SendText(marker + "\r\n")
		z.wait("end marker", func() bool { return strings.Contains(tab.term.String(), marker) })
		if got := tab.term.ScrollbackLen(); got != z.prefs.Scrollback {
			t.Fatalf("expected %d scrollback lines, got %d", z.prefs.Scrollback, got)
		}
		if strings.Contains(tab.term.String(), "�") {
			t.Fatal("malformed UTF-8 under pressure")
		}
		tab.term.SendText("\x1b[2J\x1b[H")
		z.wait("clear visible screen", func() bool { return strings.TrimSpace(tab.term.String()) == "" })
		z.drain()
		if i == 0 {
			base = z.metric("warm after 4096 lines")
		}
		if (i+1)%20 == 0 {
			z.metric(fmt.Sprint("lines=", (i+1)*4096))
		}
		if i%10 == 4 {
			z.visibility(false)
		}
		if i%10 == 9 {
			z.visibility(true)
			z.dimensions(1364, 821, 96)
		}
	}
	finish := z.metric("finished")
	if finish.heap > base.heap+8 || finish.gdi > base.gdi+5 {
		t.Fatal("persistent resource growth")
	}
	t.Logf("%d lines with wide characters completed in %v", n*4096, time.Since(start).Round(time.Millisecond))
}
