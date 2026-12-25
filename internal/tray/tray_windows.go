// Package tray owns a private Win32 message window. All calls affecting the
// notification icon and its menu run on this window's OS thread.
package tray

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/brand"
	"golang.org/x/sys/windows"
)

const (
	wmClose      = 0x10
	wmDestroy    = 2
	wmTray       = 0x8000 + 11
	wmLButtonUp  = 0x202
	wmRButtonUp  = 0x205
	wmTimer      = 0x113
	nimAdd       = 0
	nimDelete    = 2
	nimModify    = 1
	nifGUID      = 0x20
	retryTimer   = 1
	wmEndSession = 0x16
)

var (
	owner         atomic.Pointer[Icon]
	trayCallback  = windows.NewCallback(dispatchTray)
	user          = windows.NewLazySystemDLL("user32.dll")
	shellNotify   = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	moduleHandle  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	defWindowProc = user.NewProc("DefWindowProcW")
	postMessage   = user.NewProc("PostMessageW")
)

type windowClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	SmallIcon                          uintptr
}

type point struct{ X, Y int32 }
type message struct {
	Window  uintptr
	Message uint32
	W, L    uintptr
	Time    uint32
	Point   point
	Private uint32
}

type notifyData struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	InfoTitle           [64]uint16
	InfoFlags           uint32
	GUID                windows.GUID
	BalloonIcon         uintptr
}

type Icon struct {
	removed          atomic.Bool
	notify           func(uintptr, *notifyData) bool
	backoff          uint32
	hwnd             atomic.Uintptr
	visible          atomic.Bool
	done             chan struct{}
	show, hide, quit func()
	data             notifyData
	taskbarCreated   uintptr
}

func wide(text string) *uint16 { p, _ := windows.UTF16PtrFromString(text); return p }

// Explorer associates GUIDs with the executable path. Stable per-install
// identity lets a new run retire a ghost left by a crash, without taking
// ownership of another installation. Nothing is written to the registry here.
func identity(path string) windows.GUID {
	h := sha256.Sum256([]byte("HShell/tray/v1\x00" + strings.ToLower(filepath.Clean(path))))
	g := windows.GUID{Data1: binary.LittleEndian.Uint32(h[:]), Data2: binary.LittleEndian.Uint16(h[4:]), Data3: binary.LittleEndian.Uint16(h[6:])&0x0fff | 0x8000}
	copy(g.Data4[:], h[8:16])
	g.Data4[0] = g.Data4[0]&0x3f | 0x80
	return g
}

func dispatchTray(hwnd, msg, w, l uintptr) uintptr {
	if i := owner.Load(); i != nil && i.hwnd.Load() == hwnd {
		return i.windowProc(hwnd, msg, w, l)
	}
	r, _, _ := defWindowProc.Call(hwnd, msg, w, l)
	return r
}
func systemNotify(action uintptr, data *notifyData) bool {
	ok, _, _ := shellNotify.Call(action, uintptr(unsafe.Pointer(data)))
	return ok != 0
}
func Start(show, hide, quit func()) (*Icon, error) {
	return startWithNotifier(show, hide, quit, systemNotify)
}

func startWithNotifier(show, hide, quit func(), notify func(uintptr, *notifyData) bool) (*Icon, error) {
	i := &Icon{done: make(chan struct{}), show: show, hide: hide, quit: quit, notify: notify}
	if !owner.CompareAndSwap(nil, i) {
		return nil, errors.New("托盘已启动")
	}
	started := make(chan error, 1)
	go i.loop(started)
	if err := <-started; err != nil {
		return nil, err
	}
	return i, nil
}

func (i *Icon) Available() bool { return i != nil && i.visible.Load() }
func (i *Icon) Close() {
	if i == nil {
		return
	}
	if hwnd := i.hwnd.Load(); hwnd != 0 {
		postMessage.Call(hwnd, wmClose, 0, 0)
	}
	select {
	case <-i.done:
	case <-time.After(1200 * time.Millisecond):
		// A menu or nested system dialog may delay WM_CLOSE.
		i.remove()
	}
}

func tooltip(pid int) string {
	return fmt.Sprintf("%s · PID %d\n单击显示窗口，右键打开菜单", brand.DisplayName, pid)
}

func (i *Icon) loop(started chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(i.done)
	defer owner.CompareAndSwap(i, nil)
	instance, _, _ := moduleHandle.Call(0)
	className := wide("HShell.Tray.1")
	wc := windowClass{Instance: instance, ClassName: className, Proc: trayCallback}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if atom, _, e := user.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		started <- fmt.Errorf("注册托盘窗口失败: %w", e)
		return
	}
	defer user.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(className)), instance)
	i.taskbarCreated, _, _ = user.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	hwnd, _, err := user.NewProc("CreateWindowExW").Call(0x80, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(wide("HShell.Tray"))), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		started <- fmt.Errorf("创建托盘窗口失败: %w", err)
		return
	}
	i.hwnd.Store(hwnd)
	defer i.hwnd.Store(0)
	// Resource 3 is also the main HShell window's icon.
	small, _, _ := user.NewProc("GetSystemMetrics").Call(49)
	icon, _, _ := user.NewProc("LoadImageW").Call(instance, 3, 1, small, small, 0)
	if icon != 0 {
		defer user.NewProc("DestroyIcon").Call(icon)
	} else {
		icon, _, _ = user.NewProc("LoadIconW").Call(instance, 3)
	}
	if icon == 0 {
		icon, _, _ = user.NewProc("LoadIconW").Call(0, 32512)
	}
	if icon == 0 {
		started <- errors.New("无法加载托盘图标")
		user.NewProc("DestroyWindow").Call(hwnd)
		return
	}
	path, e := os.Executable()
	if e != nil {
		started <- e
		user.NewProc("DestroyWindow").Call(hwnd)
		return
	}
	i.data = notifyData{Size: uint32(unsafe.Sizeof(i.data)), Window: hwnd, ID: 1, Flags: 1 | 2 | 4 | nifGUID, Callback: wmTray, Icon: icon, GUID: identity(path)}
	defer i.remove()
	tip, _ := windows.UTF16FromString(tooltip(os.Getpid()))
	copy(i.data.Tip[:], tip)
	i.reconcile(true)
	started <- nil
	get := user.NewProc("GetMessageW")
	dispatch := user.NewProc("DispatchMessageW")
	var msg message
	for {
		ret, _, _ := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
	runtime.KeepAlive(className)
}

// First launch removes only our own stale registration. Repeated taskbar
// messages update an existing icon in place, adding only when it is absent.
func (i *Icon) register(first bool) bool {
	if i.removed.Load() || i.data.Window == 0 {
		return false
	}
	if first {
		i.notify(nimDelete, &i.data)
	}
	ok := !first && i.notify(nimModify, &i.data)
	if !ok {
		ok = i.notify(nimAdd, &i.data)
	}
	if i.removed.Load() {
		if ok {
			i.notify(nimDelete, &i.data)
		}
		return false
	}
	i.visible.Store(ok)
	return ok
}
func (i *Icon) reconcile(first bool) {
	user.NewProc("KillTimer").Call(i.data.Window, retryTimer)
	if i.register(first) {
		i.backoff = 0
		return
	}
	if i.removed.Load() {
		return
	}
	i.backoff = min(60000, max(3000, i.backoff*2))
	user.NewProc("SetTimer").Call(i.data.Window, retryTimer, uintptr(i.backoff), 0)
}
func (i *Icon) remove() {
	if i.data.Window == 0 || i.removed.Swap(true) {
		return
	}
	i.visible.Store(false)
	i.notify(nimDelete, &i.data)
}

func (i *Icon) windowProc(hwnd, msg, w, l uintptr) uintptr {
	switch {
	case msg == wmTray:
		switch l {
		case wmLButtonUp:
			go i.show()
		case wmRButtonUp:
			i.menu(hwnd)
		}
	case msg == wmDestroy:
		i.remove()
		user.NewProc("PostQuitMessage").Call(0)
	case msg == wmClose:
		user.NewProc("DestroyWindow").Call(hwnd)
	case msg == wmEndSession && w != 0:
		i.remove()
	case msg == wmTimer && w == retryTimer:
		if !i.Available() {
			i.reconcile(false)
		}
	case i.taskbarCreated != 0 && msg == i.taskbarCreated:
		i.reconcile(false)
	default:
		r, _, _ := defWindowProc.Call(hwnd, msg, w, l)
		return r
	}
	return 0
}

func (i *Icon) menu(hwnd uintptr) {
	menu, _, _ := user.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user.NewProc("DestroyMenu").Call(menu)
	add := user.NewProc("AppendMenuW")
	add.Call(menu, 0, 1, uintptr(unsafe.Pointer(wide("显示主窗口"))))
	add.Call(menu, 0, 2, uintptr(unsafe.Pointer(wide("最小化到托盘"))))
	add.Call(menu, 0x800, 0, 0)
	add.Call(menu, 0, 3, uintptr(unsafe.Pointer(wide("退出 HShell"))))
	user.NewProc("SetMenuDefaultItem").Call(menu, 1, 0)
	var p point
	user.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	user.NewProc("SetForegroundWindow").Call(hwnd)
	choice, _, _ := user.NewProc("TrackPopupMenuEx").Call(menu, 0x100|0x80|0x20|0x02, uintptr(p.X), uintptr(p.Y), hwnd, 0)
	postMessage.Call(hwnd, 0, 0, 0)
	i.choose(choice)
}

func (i *Icon) choose(choice uintptr) {
	switch choice {
	case 1:
		go i.show()
	case 2:
		go i.hide()
	case 3:
		go i.quit()
	}
}
