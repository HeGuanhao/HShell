package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

func TestIdlePreferences(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "settings.json")
	if err := profiles.WriteConfig(config, map[string]int{"Font": 15, "Scrollback": 1000, "Interval": 4}); err != nil {
		t.Fatal(err)
	}
	if got, err := readPrefs(root); err != nil || got.IdleMinutes != 30 || got.TransferLimit != 10 {
		t.Fatal("missing defaults for legacy settings", err)
	}
	p := defaultPrefs()
	for _, n := range append([]int{-10, 999999, 37, 1440, maxIdleMinutes, maxIdleMinutes + 1}, idleMinutes...) {
		p.IdleMinutes = n
		if err := profiles.WriteConfig(config, p); err != nil {
			t.Fatal(err)
		}
		want := n
		if want < 0 || want > maxIdleMinutes {
			want = 30
		}
		if got, err := readPrefs(root); err != nil || got.IdleMinutes != want {
			t.Fatal(n, err)
		}
	}
}

func TestIdleSessionMenu(t *testing.T) {
	z := newStudio(t)
	options := submenuOptions(cmdIdle)
	if len(options) < 3 {
		t.Fatal("missing choices")
	}
	for _, opt := range options {
		if opt.id == cmdIdleCustom {
			continue
		}
		win.SendMessage(z.hwnd, win.WM_COMMAND, uintptr(opt.id), 0)
		if !z.checked(opt.id) {
			t.Fatal(opt.title)
		}
	}
	z.savePrefs()
	if got, err := readPrefs(z.root); err != nil || got.IdleMinutes != 0 {
		t.Fatal("never timeout did not persist", err)
	}
	_, tab := z.launch()
	z.remote.SetIdleTimeout(200 * time.Millisecond)
	z.wait("idle session", func() bool { return tab.state == "closed" })
	if !strings.Contains(tab.msg, "HS3017") || !strings.Contains(tab.msg, "空闲") {
		t.Fatal(tab.msg)
	}
	z.command(cmdIdleBase + len(idleMinutes) - 1)
	z.reconnect(tab, false)
	z.wait("reconnect after idle", func() bool { return z.active.online() && z.active != tab })
}

// Exercise the unmodified default against a live loopback SSH connection.
// Keep monitor samples, timers and keepalives flowing without keyboard input.
func TestDefaultIdleWallClock(t *testing.T) {
	if os.Getenv("HSHELL_REAL_IDLE_TEST") != "1" {
		t.Skip("set HSHELL_REAL_IDLE_TEST=1 for a 30 minute desktop session")
	}
	z := newStudio(t)
	_, tab := z.launch()
	if z.prefs.IdleMinutes != 30 {
		t.Fatal(z.prefs.IdleMinutes)
	}
	z.queueSample(1)
	start := time.Now()
	const check = 901
	if win.SetTimer(z.hwnd, check, 10000, 0) == 0 {
		t.Fatal("timer")
	}
	defer win.KillTimer(z.hwnd, check)
	monitored := 0
	var msg win.MSG
	for tab.online() {
		if z.nextMessage(&msg) <= 0 {
			t.Fatal("message loop stopped")
		}
		if msg.Message == win.WM_TIMER && msg.WParam == check && time.Since(start) > 31*time.Minute {
			t.Fatal("default idle deadline missed")
		}
		if msg.Message == win.WM_TIMER && msg.WParam == sampleTimer {
			monitored++
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
	elapsed := time.Since(start)
	t.Logf("disconnected after %v, %d monitor timers", elapsed.Round(time.Millisecond), monitored)
	if elapsed < 30*time.Minute-5*time.Second || elapsed > 31*time.Minute || monitored < 2 ||
		!strings.Contains(tab.msg, "HS3017") {
		t.Fatal(elapsed, tab.msg, monitored)
	}
}

func TestTransferLimitPreferences(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "settings.json")
	for _, n := range []int{-1, 0, 1, 4, 6, 10, 11, 19, 20, 21, 999} {
		p := defaultPrefs()
		p.TransferLimit = n
		if err := profiles.WriteConfig(config, p); err != nil {
			t.Fatal(err)
		}
		want := n
		if n < 1 || n > 20 {
			want = 10
		}
		if got, err := readPrefs(root); err != nil || got.TransferLimit != want {
			t.Fatalf("stored %d: got %d, want %d (%v)", n, got.TransferLimit, want, err)
		}
	}
}

func TestTransferLimitsAndEstimate(t *testing.T) {
	z := newStudio(t)
	options := submenuOptions(cmdParallel)
	if z.prefs.TransferLimit != 10 || len(options) != 20 || !z.checked(options[9].id) {
		t.Fatal("default limit or number of choices")
	}
	if parallelValue(cmdParallelBase-1) != 0 || parallelValue(cmdParallelBase+20) != 0 {
		t.Fatal("invalid transfer limit accepted")
	}
	for i, v := range options {
		if strings.Contains(v.title, "默认") != (i == 9) {
			t.Fatal(v.title)
		}
		win.SendMessage(z.hwnd, win.WM_COMMAND, uintptr(v.id), 0)
		if z.prefs.TransferLimit != i+1 || !z.checked(v.id) {
			t.Fatal(v.title)
		}
	}
	z.savePrefs()
	if got, err := readPrefs(z.root); err != nil || got.TransferLimit != remote.MaxParallelTransfers {
		t.Fatal(err)
	}
	tr := remote.Transfer{State: "running", Total: 80 << 20, Completed: 10 << 20, BytesPerSecond: 1 << 20}
	if eta := transferEstimate(tr); !strings.Contains(eta, "1 分 10 秒") || !strings.Contains(eta, "MB/s") {
		t.Fatal(eta)
	}
	tr.Step = "校验完整文件"
	if transferEstimate(tr) != "" {
		t.Fatal("stale estimate")
	}
}
