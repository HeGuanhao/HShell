package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Fault injection is confined to a throwaway test process. No command-line
// switch or environment variable in the shipped executable can trigger it.
func TestCrashLogChild(t *testing.T) {
	mode := os.Getenv("HSHELL_CRASH_TEST_CHILD")
	if mode == "" {
		t.Skip("subprocess only")
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// A normal Explorer launch of a windowsgui executable has no console.
	// Leave the parent's pipe in place for the worker case to test both paths.
	if mode != "worker" {
		if err := windows.SetStdHandle(windows.STD_ERROR_HANDLE, 0); err != nil {
			t.Fatal(err)
		}
	}
	if mode == "memory" {
		// Restrict only this child, then request one allocation larger
		// than its remaining allowance. Never exhaust the host machine.
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(job)
		var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY
		limits.ProcessMemoryLimit = readProcessCounters(windows.CurrentProcess()).private + 16<<20
		if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
			t.Fatal(err)
		}
		if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
			t.Fatal(err)
		}
	}
	log, err := startCrashLog(root)
	if err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "normal":
		log.finish("")
		if h, _ := windows.GetStdHandle(windows.STD_ERROR_HANDLE); h != 0 {
			t.Fatal("stderr was not restored")
		}
	case "window":
		z := newStudio(t)
		z.post(func() { panic("window callback fixture") })
		win.SendMessage(z.hwnd, wmWork, 0, 0)
	case "worker":
		go func() { panic("worker fixture") }()
		select {}
	case "fatal":
		var mu sync.Mutex
		mu.Unlock()
	case "memory":
		runtime.KeepAlive(make([]byte, 64<<20))
		t.Fatal("expected allocation to exceed the child process limit")
	case "kill":
		p, err := os.FindProcess(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		t.Fatal(p.Kill())
	default:
		t.Fatal("unexpected child mode")
	}
}

func TestCrashLog(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, match string }{
		{"normal", ""}, {"worker", "panic: worker fixture"}, {"window", "panic: window callback fixture"},
		{"fatal", "fatal error: sync: unlock of unlocked mutex"}, {"kill", ""}, {"memory", "runtime: VirtualAlloc"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			if tc.mode == "window" && os.Getenv("HSHELL_UI_TEST") != "1" {
				t.Skip("set HSHELL_UI_TEST=1 for a native window callback")
			}
			if tc.mode == "memory" && os.Getenv("HSHELL_CRASH_MEMORY_TEST") != "1" {
				t.Skip("set HSHELL_CRASH_MEMORY_TEST=1 to exercise a child process memory limit")
			}
			root := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestCrashLogChild$")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "HSHELL_CRASH_TEST_CHILD="+tc.mode, "GOMEMLIMIT=128MiB", "GOTRACEBACK=single", "HSHELL_PRIVATE_FIXTURE=never-log-me")
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil || (err == nil) != (tc.mode == "normal") {
				t.Fatalf("child %v: %s", err, out)
			}
			// Use the real startup path to promote the previous run, then
			// check that this clean exit keeps only the archived report.
			log, err := startCrashLog(root)
			if err != nil {
				t.Fatal(err)
			}
			log.finish("")
			dir := filepath.Join(root, crashDir)
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.mode == "normal" {
				if len(files) != 0 || log.previous {
					t.Fatal("clean exit left a report")
				}
				return
			}
			if !log.previous || len(files) != 1 || filepath.Ext(files[0].Name()) != ".log" {
				t.Fatalf("missing report %v: %s", files, out)
			}
			data, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
			if err != nil {
				t.Fatal(err)
			}
			s := string(data)
			for _, want := range []string{crashSignature, "HShell " + version, "pid=", "started=", "134217728 bytes",
				"system_commit=", "private=", "go_heap=", "handles=", tc.match} {
				if !strings.Contains(s, want) {
					t.Fatalf("missing %q: %s", want, s)
				}
			}
			if strings.Contains(s, "never-log-me") || strings.Contains(s, "system_commit=0/0") || strings.Contains(s, " private=0 ") {
				t.Fatal("unexpected environment data or missing counters", s)
			}
			if strings.Contains(s, "crash_windows_test.go:") != (tc.match != "") {
				t.Fatal("unexpected stack trace", s)
			}
			if tc.mode == "memory" {
				if !strings.Contains(s, "process_limit=") || !strings.Contains(s, "fatal error:") {
					t.Fatal("missing process limit or memory failure reason", s)
				}
				for _, line := range strings.Split(s, "\n") {
					if strings.HasPrefix(line, "Windows job") || strings.HasPrefix(line, "runtime: VirtualAlloc") || strings.HasPrefix(line, "fatal error:") {
						t.Log(strings.TrimSpace(line))
					}
				}
			}
			if found, err := archiveCrashLogs(dir); err != nil || found {
				t.Fatal("reported an old crash again", err)
			}
		})
	}
}

func TestCrashLogRetention(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := range crashKeep + 3 {
		write(fmt.Sprintf("crash-20261228-1200%02d-0000001234.tmp", i), crashSignature+"fixture")
	}
	write("crash-20261227-120000-0000001234.log", "personal")
	write("crash-20261227-120000-0000001234.tmp", crashSignature+"collision")
	write("keep.log", crashSignature)
	if found, err := archiveCrashLogs(dir); err != nil || !found {
		t.Fatal(found, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != crashKeep+3 || files[2].Name() != "crash-20261228-120003-0000001234.log" {
		t.Fatal(files, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "crash-20261227-120000-0000001234.log"))
	if err != nil || string(data) != "personal" {
		t.Fatal("unrelated file changed")
	}
}

func TestCrashLogUnavailable(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, crashDir), []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	log, err := startCrashLog(root)
	if err == nil || log != nil {
		t.Fatal("unexpected recorder", err)
	}
	log.finish("")
	if err := checkWritable(root); err != nil {
		t.Fatal("optional logging blocked application startup", err)
	}
}

func TestCrashLogUnexpectedQuit(t *testing.T) {
	root := t.TempDir()
	log, err := startCrashLog(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(log.file.Name())
	if archived, err := archiveCrashLogs(dir); err != nil || archived {
		t.Error("archived a live process", err)
	}
	log.finish("WM_QUIT without a close request")
	if archived, err := archiveCrashLogs(dir); err != nil || !archived {
		t.Fatal("unexpected exit lost", err)
	}
	data, err := os.ReadFile(strings.TrimSuffix(log.file.Name(), ".tmp") + ".log")
	if err != nil || !strings.Contains(string(data), "WM_QUIT without a close request") {
		t.Fatal("missing exit reason", err)
	}
}

func TestCrashLogMenu(t *testing.T) {
	z := newStudio(t)
	for i, g := range groups {
		if !strings.HasPrefix(g.title, "帮助") {
			continue
		}
		menu := win.GetSubMenu(z.menuHandle, int32(i))
		var title [64]uint16
		item := win.MENUITEMINFO{FMask: win.MIIM_STRING, DwTypeData: &title[0], Cch: uint32(len(title))}
		item.CbSize = uint32(unsafe.Sizeof(item))
		if win.GetMenuItemInfo(menu, cmdCrashDirectory, 0, &item) &&
			readWide(title[:]) == "打开崩溃日志目录" && z.canRun(cmdCrashDirectory) {
			return
		}
	}
	t.Fatal("missing crash directory command on the home screen")
}

func TestCrashLogWindowsEvent(t *testing.T) {
	start := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	ft := windows.NsecToFiletime(start.UnixNano())
	event := fmt.Sprintf(`<Event><System><TimeCreated SystemTime="2026-02-03T04:06:00Z"/>
		<Computer>private-machine</Computer></System><EventData>
		<Data>HShell.exe</Data><Data>1.0.0.0</Data><Data>0</Data>
		<Data>ntdll.dll</Data><Data>10.0</Data><Data>0</Data>
		<Data>c0000005</Data><Data>0000000000001234</Data>
		<Data>2a</Data><Data>%08x%08x</Data>
		<Data>C:\private-path\HShell.exe</Data></EventData></Event>`, ft.HighDateTime, ft.LowDateTime)
	for _, input := range []string{event, strings.Replace(event, "<Data>2a", `<Data Name="ProcessId">0x2a`, 1)} {
		name, line := parseCrashEvent(input)
		if name != crashBaseName(start, 42)+".log" || strings.Contains(line, "private") ||
			!strings.Contains(line, "exception=0xC0000005 module=ntdll.dll offset=0x1234") {
			t.Fatal(name, line)
		}
	}
	for _, bad := range []string{"", strings.Replace(event, "HShell.exe", "unrelated.exe", 1),
		strings.Replace(event, "ntdll.dll", "C:\\private.dll", 1), strings.Replace(event, "c0000005", "invalid", 1)} {
		if name, line := parseCrashEvent(bad); name != "" || line != "" {
			t.Fatal("unexpected match", name, line)
		}
	}
}
