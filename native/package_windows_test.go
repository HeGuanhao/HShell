package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/testssh"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func processCPU(t *testing.T, proc windows.Handle) time.Duration {
	var start, end, kernel, userTime windows.Filetime
	if err := windows.GetProcessTimes(proc, &start, &end, &kernel, &userTime); err != nil {
		t.Fatal(err)
	}
	ticks := func(tm windows.Filetime) uint64 { return uint64(tm.HighDateTime)<<32 | uint64(tm.LowDateTime) }
	return time.Duration(ticks(kernel)+ticks(userTime)) * 100 * time.Nanosecond
}

// Verify the packaged binary, including the real tray window, without using
// any existing HShell data or controlling a user's active instance.
func TestPackaged(t *testing.T) { checkPackage(t, 0) }

func TestPackagedSession(t *testing.T) {
	seconds, _ := strconv.Atoi(os.Getenv("HSHELL_CONNECTED_SECONDS"))
	if seconds < 10 || os.Getenv("HSHELL_UI_TEST") != "1" {
		t.Skip("set HSHELL_UI_TEST=1 and HSHELL_CONNECTED_SECONDS >= 10")
	}
	checkPackage(t, time.Duration(seconds)*time.Second)
}

func checkPackage(t *testing.T, duration time.Duration) {
	t.Helper()
	exe := os.Getenv("HSHELL_TEST_EXE")
	if exe == "" {
		t.Skip("HSHELL_TEST_EXE points to the compiled HShell.exe")
	}
	if win.FindWindow(wide(appClass), nil) != 0 {
		t.Skip("another instance is already running")
	}
	if !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Base(exe), "HShell.exe") {
		t.Fatal("a full HShell.exe path is required")
	}
	temp := t.TempDir()
	// Execute a byte-for-byte copy in a fresh installation, with a separate
	// working directory and LocalAppData. Never touch an existing address book.
	install := filepath.Join(temp, "中文 Programs", "HShell")
	if err := os.MkdirAll(install, 0700); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	exe = filepath.Join(install, "HShell.exe")
	if err = os.WriteFile(exe, payload, 0700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(temp, "HShell")
	var original map[string]string
	var server *testssh.Server
	var profile profiles.Profile
	if duration > 0 {
		server, profile = seedConnection(t, temp)
		original = dataFiles(t, legacy)
		if _, err := prepareData(install, legacy, acceptImport); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(exe)
	cmd.Dir = temp
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GOMAXPROCS", "GOMEMLIMIT", "LOCALAPPDATA":
		default:
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "LOCALAPPDATA="+temp)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	before := time.Now()
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	pid := uint32(cmd.Process.Pid)
	// Even a failed assertion must remove this test process's own tray icon.
	// Validate its owner again before sending any message during cleanup.
	var trayWindow win.HWND
	finished := false
	defer func() {
		if finished {
			return
		}
		select {
		case <-ended:
			return
		default:
		}
		var owner uint32
		if trayWindow != 0 && win.GetWindowThreadProcessId(trayWindow, &owner) != 0 && owner == pid {
			var result uintptr
			user.NewProc("SendMessageTimeoutW").Call(uintptr(trayWindow), win.WM_CLOSE, 0, 0, 2, 2000, uintptr(unsafe.Pointer(&result)))
		}
		_ = cmd.Process.Kill()
	}()
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(proc)
	window := func(class string) win.HWND {
		for time.Since(before) < time.Second*8 {
			h := win.FindWindow(wide(class), nil)
			var owner uint32
			if h != 0 && win.GetWindowThreadProcessId(h, &owner) != 0 && owner == pid {
				return h
			}
			select {
			case e := <-ended:
				t.Fatalf("early exit: %v", e)
			case <-time.After(5 * time.Millisecond):
			}
		}
		t.Fatalf("missing %s window", class)
		return 0
	}
	hwnd := window(appClass)
	created := time.Since(before)
	trayWindow = window("HShell.Tray.1")
	idle, _, _ := user.NewProc("WaitForInputIdle").Call(uintptr(proc), 8000)
	if idle != 0 {
		t.Fatalf("GUI not ready, WaitForInputIdle = %d", idle)
	}
	var result uintptr
	call := func(msg uint32) {
		if msg == win.WM_PAINT {
			// Hidden windows need an explicit update region for BeginPaint.
			win.InvalidateRect(hwnd, nil, false)
		}
		ok, _, e := user.NewProc("SendMessageTimeoutW").Call(uintptr(hwnd), uintptr(msg), 0, 0, 2, 5000, uintptr(unsafe.Pointer(&result)))
		if ok == 0 {
			t.Fatalf("GUI timeout %x: %v", msg, e)
		}
	}
	call(0)
	t.Logf("main window %v, tray + responsive queue %v", created.Round(time.Millisecond), time.Since(before).Round(time.Millisecond))
	if server != nil {
		checkSession(t, server, profile, hwnd, proc, duration, call)
	}
	call(wmHide)
	if win.IsWindowVisible(hwnd) {
		t.Error("tray hide failed")
	}
	t.Logf("initial hidden %s", processFootprint(proc))
	seconds, _ := strconv.Atoi(os.Getenv("HSHELL_IDLE_SECONDS"))
	if seconds <= 0 {
		seconds = 5
	}
	// Report warm-up separately, so one-time initialization isn't mistaken for
	// a periodic background load.
	init := processCPU(t, proc)
	elapsed := time.Now()
	warmup := time.After(5 * time.Second)
	if seconds > 10 {
		select {
		case e := <-ended:
			t.Fatalf("early idle exit: %v", e)
		case <-warmup:
		}
		t.Logf("first 5s after readiness: cpu=%s %s", processCPU(t, proc)-init, processFootprint(proc))
		init = processCPU(t, proc)
		elapsed = time.Now()
		seconds -= 5
	}
	select {
	case e := <-ended:
		t.Fatalf("idle exit: %v", e)
	case <-time.After(time.Duration(seconds) * time.Second):
	}
	used := processCPU(t, proc) - init
	t.Logf("idle for %s: CPU %v (%.4f%% of %d CPUs) %s", time.Since(elapsed).Round(time.Millisecond), used, float64(used)/float64(time.Since(elapsed))*100/float64(runtime.NumCPU()), runtime.NumCPU(), processFootprint(proc))
	if win.PostMessage(hwnd, win.WM_CLOSE, 0, 0) == 0 {
		t.Fatal("could not request clean exit")
	}
	select {
	case e := <-ended:
		finished = true
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("exit stalled")
	}
	if b, err := os.ReadFile(filepath.Join(install, "data", dataMarker)); err != nil || string(b) != markerContents {
		t.Fatal("data was not initialized beside the installed executable", err)
	}
	path := filepath.Join(install, "data", "connections.json")
	if server != nil {
		verifySavedProfile(t, path, profile)
		if after := dataFiles(t, legacy); len(after) != len(original) || after["connections.json"] != original["connections.json"] {
			t.Fatal("changed legacy backup")
		}
	} else if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatalf("unexpected data on idle launch: %v", e)
	} else if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatal("created a legacy data folder")
	}
}
