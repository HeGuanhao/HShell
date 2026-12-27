package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

const (
	iconResource = 3
	iconSmall    = 0
	iconBig      = 1
	iconSmall2   = 2
)

var loadImage = user.NewProc("LoadImageW")

// Keep the same icon for all Windows consumers of the same physical size.
// The HWND and its class can hold these handles until both are destroyed.
type windowIcons struct {
	loaded map[int32]win.HICON
	dpi    uint32
}

func (i *windowIcons) close() {
	for _, icon := range i.loaded {
		win.DestroyIcon(icon)
	}
	*i = windowIcons{}
}

func (a *desktop) windowIcon(kind uintptr, dpi uint32) win.HICON {
	metric := int32(win.SM_CXSMICON)
	switch kind {
	case iconBig:
		metric = win.SM_CXICON
	case iconSmall, iconSmall2:
	default:
		return 0
	}
	if dpi < 96 || dpi > 480 {
		dpi = max(96, a.icons.dpi)
	}
	side := win.GetSystemMetricsForDpi(metric, dpi)
	if side < 1 || side > 256 {
		return 0
	}
	if icon := a.icons.loaded[side]; icon != 0 {
		return icon
	}
	// Load private handles, as LR_SHARED may return the first DPI requested.
	res, _, _ := loadImage.Call(uintptr(a.inst), iconResource, 1, uintptr(side), uintptr(side), 0)
	if res == 0 {
		return 0
	}
	if a.icons.loaded == nil {
		a.icons.loaded = make(map[int32]win.HICON)
	}
	a.icons.loaded[side] = win.HICON(res)
	return win.HICON(res)
}

func (a *desktop) setWindowIcons(dpi uint32) {
	a.icons.dpi = max(96, min(dpi, 480))
	for _, kind := range []uintptr{iconSmall, iconBig} {
		if h := a.windowIcon(kind, a.icons.dpi); h != 0 {
			win.SendMessage(a.hwnd, win.WM_SETICON, kind, uintptr(h))
		}
	}
}

// Use the actual basename, including any suffix added by the browser. Never
// put the full path, account, server or active terminal title in this label.
type processIdentity struct {
	file, pid string
}

func localProcess() processIdentity {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = appName + ".exe"
	}
	return processIdentity{file: filepath.Base(exe), pid: strconv.Itoa(os.Getpid())}
}

func (a *desktop) drawProcess(r rect) {
	c := &a.c
	c.fill(rect{r.x, r.y + 6, 1, r.h - 12}, border)
	c.symbol(rect{r.x + 17, r.y + 10, 16, 16}, "Monitor", label)
	c.text(rect{r.x + 40, r.y + 5, r.w - 42, 25}, a.process.file, 14, bold, textColor, left)
	pid := "PID " + a.process.pid
	button := rect{r.x + 11, r.y + 34, r.w - 127, 27}
	a.area("copy-pid", button, "复制进程号 "+a.process.pid, func() { a.copy(a.process.pid) })
	if a.hot == "copy-pid" {
		c.box(button, pale, pale, 5)
	}
	fontSize := 13
	if c.measure(pid, fontSize, normal) > button.w-26 {
		fontSize = 12
	}
	c.text(rect{button.x + 6, button.y, button.w - 26, button.h}, pid, fontSize, normal, label, left)
	c.symbol(rect{min(button.right()-18, button.x+13+c.measure(pid, fontSize, normal)), button.y + 6, 15, 15}, "Copy", blue)
	a.link("open-task-manager", rect{r.right() - 113, button.y, 113, button.h}, "打开任务管理器", "", blue, a.openTaskManager)
}

// Only an explicit click starts Task Manager. No monitoring thread, shell
// command, external process enumeration or requests for elevation.
func taskManagerPath() (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Taskmgr.exe"), nil
}

func (a *desktop) openTaskManager() {
	path, err := taskManagerPath()
	if err == nil {
		cmd := exec.Command(path)
		cmd.Dir = filepath.Dir(path)
		if err = cmd.Start(); err == nil {
			_ = cmd.Process.Release()
			return
		}
	}
	a.problem(diag.External, "无法打开任务管理器，请按 Ctrl+Shift+Esc")
}
