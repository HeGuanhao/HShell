package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/testssh"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func seedConnection(t *testing.T, tmp string) (*testssh.Server, profiles.Profile) {
	t.Helper()
	s, err := testssh.Start(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	b, err := profiles.Load(filepath.Join(tmp, "HShell", "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := blank()
	p.Name, p.User, p.Host, p.Port = "回环测试", "demo", "127.0.0.1", s.Port
	p, err = b.Save(profiles.Draft{Profile: p, Secret: s.Password, Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Trust(p.Address(), "", s.Fingerprint); err != nil {
		t.Fatal(err)
	}
	return s, p
}

func verifySavedProfile(t *testing.T, file string, p profiles.Profile) {
	t.Helper()
	b, err := profiles.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	saved := b.List()
	if len(saved) != 1 || saved[0].ID != p.ID || saved[0].LastUsed <= 0 || !saved[0].Remembered {
		t.Fatal("missing recent connection")
	}
	data, err := os.ReadFile(file)
	if err != nil || bytes.Contains(data, []byte("Linux 6.8")) || bytes.Contains(data, []byte("worker")) {
		t.Fatal("monitoring data in profile")
	}
}

// Use a disposable, identical layout to locate the row. All messages go only to
// the hidden child HWND whose owning process was verified by checkPackage.
func recentRow(t *testing.T, hwnd win.HWND, p profiles.Profile) uintptr {
	t.Helper()
	var result uintptr
	ok := t.Run("recent", func(t *testing.T) {
		z := newStudio(t)
		var client win.RECT
		if !win.GetClientRect(hwnd, &client) {
			t.Fatal("no client rectangle")
		}
		dpi := max(96, int(win.GetDpiForWindow(hwnd)))
		z.profiles = []profiles.Profile{p}
		z.dimensions(int(client.Right)*96/dpi, int(client.Bottom)*96/dpi, dpi)
		for _, area := range z.areas {
			if area.id == "recent"+p.ID {
				x := z.c.px(area.x + area.w/2)
				y := z.c.px(area.y + area.h/2)
				result = uintptr(x) | uintptr(y)<<16
				t.Logf("area %d × %d, dpi=%d, saved row %d,%d", client.Right, client.Bottom, dpi, x, y)
				return
			}
		}
		t.Fatal("no recent connection in this layout")
	})
	if !ok || result == 0 {
		t.FailNow()
	}
	return result
}

// Exercise the shipped executable with the server outside its process. Repaint
// on sample changes so that the hidden window still renders real terminal data.
// No desktop input, shared clipboard, outside host or real profile is involved.
func checkSession(t *testing.T, s *testssh.Server, p profiles.Profile, hwnd win.HWND, proc windows.Handle, duration time.Duration, call func(uint32)) {
	t.Helper()
	if win.IsWindowVisible(hwnd) {
		t.Fatal("test instance must be hidden")
	}
	call(win.WM_PAINT)
	if win.GetWindow(hwnd, win.GW_CHILD) == 0 {
		t.Fatal("welcome screen was not painted")
	}
	t.Logf("welcome %s", processFootprint(proc))
	row := recentRow(t, hwnd, p)
	// Target this hidden child directly. Unfocused test desktops can filter
	// a synthesized button-down from the posted mouse queue. Wait for both
	// halves of the click, with the native MK_LBUTTON flag on button-down.
	for _, msg := range []uint32{win.WM_LBUTTONDOWN, win.WM_LBUTTONUP} {
		w := uintptr(0)
		if msg == win.WM_LBUTTONDOWN {
			w = 1
		}
		var result uintptr
		ok, _, err := user.NewProc("SendMessageTimeoutW").Call(uintptr(hwnd), uintptr(msg), w, row, 2, 5000, uintptr(unsafe.Pointer(&result)))
		if ok == 0 {
			t.Fatalf("recent connection click %x not delivered: %v", msg, err)
		}
	}
	for deadline := time.Now().Add(10 * time.Second); s.Samples() == 0; {
		if time.Now().After(deadline) {
			t.Fatalf("packaged application failed to connect and sample, PTY=%d %s", len(s.Sizes), processFootprint(proc))
		}
		time.Sleep(50 * time.Millisecond)
	}
	checkInput := func(c rune) {
		t.Helper()
		if win.PostMessage(hwnd, win.WM_CHAR, uintptr(c), 0) == 0 {
			t.Fatal("cannot send test character")
		}
		select {
		case got := <-s.Inputs:
			if got != string(c) {
				t.Fatalf("input %q, want %q", got, c)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no activity on the SSH session")
		}
	}
	checkInput('中')
	time.Sleep(150 * time.Millisecond)
	call(win.WM_PAINT)
	t.Logf("first sample %s", processFootprint(proc))
	time.Sleep(5 * time.Second)
	call(win.WM_PAINT)
	previous := s.Samples()
	initial := previous
	base := processFootprint(proc)
	t.Logf("after warm-up %s", base)
	start := time.Now()
	cpu := processCPU(t, proc)
	next := time.Minute
	for time.Since(start) < duration {
		time.Sleep(min(250*time.Millisecond, duration-time.Since(start)))
		if samples := s.Samples(); samples > previous {
			previous = samples
			call(win.WM_PAINT)
		}
		if elapsed := time.Since(start); elapsed >= next {
			t.Logf("%v samples=%d cpu=%v %s", elapsed.Round(time.Second), previous-initial, processCPU(t, proc)-cpu, processFootprint(proc))
			next += time.Minute
		}
	}
	if s.Samples()-initial < 2 {
		t.Fatal("monitor stopped")
	}
	elapsed := time.Since(start)
	final := processFootprint(proc)
	t.Logf("active for %v samples=%d cpu=%v %s", elapsed.Round(time.Millisecond), s.Samples()-initial, processCPU(t, proc)-cpu, final)
	if final.gdi > base.gdi+5 || final.handles > base.handles+32 {
		t.Fatal("resources grew while idling on one connection")
	}
	call(wmHide)
	time.Sleep(time.Second)
	paused := s.Samples()
	cpu = processCPU(t, proc)
	time.Sleep(10 * time.Second)
	t.Logf("connected in tray for 10s: samples=%d cpu=%v %s", s.Samples()-paused, processCPU(t, proc)-cpu, processFootprint(proc))
	if s.Samples() != paused {
		t.Fatal("sampling continued in tray")
	}
	checkInput('文')
	s.Drop()
	time.Sleep(750 * time.Millisecond)
	call(0)
}
