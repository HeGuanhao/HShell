// HShell is a native Windows SSH and SFTP client.
// The Win32 message thread owns all terminal buffers, state and drawing objects.
// SSH and disk workers only hand it immutable results through the dispatch queue.
package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/brand"
	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/HeGuanhao/HShell/internal/tray"
	"github.com/HeGuanhao/HShell/internal/update"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

const (
	appName        = "HShell"
	version        = "1.6.3"
	appClass       = "HShell.Desktop.1"
	appMutex       = "Local\\HShell.3d9045c6-8ba2-4517-9bf3-098439fa80d3"
	wmWork         = 0x8000 + 40
	wmShow         = wmWork + 1
	wmHide         = wmWork + 2
	wmDPIChanged   = 0x02e0
	drawTimer      = 1
	sampleTimer    = 2
	toastTimer     = 3
	sizeTimer      = 4
	reloadTimer    = 5
	prefsTimer     = 6
	copyTimer      = 7
	selectionTimer = 8
	soundTimer     = 9
)

type layout struct {
	left, term, files, command, tree, table, scroll, modal, book, groupList, transfers rect
}
type zone struct {
	rect
	id, tip            string
	click, twice, menu func()
	tab                *sessionTab
}
type desktop struct {
	floatMonitor, floatFiles, renderingPanel      *floatingPanel
	floatNetwork, floatDisk                       *floatingPanel
	panelClassReady                               bool
	gripX, gripY                                  int
	confirmRisk                                   func(title, message string) bool
	lastCode                                      diag.Code
	sounds                                        notificationSounds
	recording                                     *recording
	views                                         []pane
	paneRegion                                    rect
	paneStart                                     int
	layout                                        int
	wakeMu                                        sync.Mutex
	wake                                          windows.Handle
	nativeLoops                                   atomic.Int32
	scrollArmed                                   bool
	menuHandle                                    win.HMENU
	frame                                         windowFrame
	captionBar                                    captionBar
	updates                                       updateUI
	dragSelection                                 selectionDrag
	lastClick                                     multiClick
	copied                                        bool
	savedPrefs                                    preferences
	prefsError                                    error
	crashNotice                                   string
	tabMenu                                       tabMenu
	fileFocus                                     bool
	wheelDelta                                    int
	hwnd                                          win.HWND
	message                                       win.MSG
	priorityTurns                                 int
	inst                                          win.HINSTANCE
	icons                                         windowIcons
	process                                       processIdentity
	tray                                          *tray.Icon
	c                                             canvas
	w, h                                          int
	loc                                           layout
	root                                          string
	book                                          *profiles.Store
	remote                                        *remote.Manager
	profiles                                      []profiles.Profile
	prefs                                         preferences
	tabs                                          []*sessionTab
	active                                        *sessionTab
	monitorPolls                                  int
	firstTab                                      int
	files                                         fileView
	transfers                                     []task
	questions                                     []authQuestion
	queues                                        []challenge
	modal                                         *popup
	fields                                        map[string]*field
	focusNext                                     string
	paintDialog                                   bool
	areas                                         []zone
	hot, down, drag                               string
	mx, my                                        int
	hoverCursor                                   win.HCURSOR
	hidden, closing, painting, frameQueued, ready bool
	onlyOutput                                    bool
	exiting                                       bool
	notice                                        string
	badNotice                                     bool
	monitorScroll                                 int
	surrogate                                     uint16
	sortGate                                      chan struct{}
	output                                        outputQueue
	work                                          chan func()
	done                                          chan struct{}
	stopping                                      atomic.Bool
}
type challenge struct {
	id    string
	check remote.HostCheck
}

var currentDesktop *desktop
var windowCallback = windows.NewCallback(dispatchWindow)
var loadCursor = user.NewProc("LoadCursorW")
var moveMemory = windows.NewLazySystemDLL("ntdll.dll").NewProc("RtlMoveMemory")

// Windows resource identifiers are small integers, not pointers into the Go heap.
func systemCursor(id uintptr) win.HCURSOR {
	cursor, _, _ := loadCursor.Call(0, id)
	return win.HCURSOR(cursor)
}

func (a *desktop) unregister() {
	if a.panelClassReady {
		user.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(wide(panelClass))), uintptr(a.inst))
		a.panelClassReady = false
	}
	user.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(wide(appClass))), uintptr(a.inst))
	a.icons.close()
}

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := runDesktop(""); err != nil && !errors.Is(err, errImportCancelled) {
		win.MessageBox(0, wide(startupProblem(err)), wide(appName), win.MB_ICONERROR)
	}
}

func runDesktop(root string) error {
	lock, err := windows.CreateMutex(nil, false, wide(appMutex))
	if lock != 0 {
		defer windows.CloseHandle(lock)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		for range 40 {
			if hwnd := win.FindWindow(wide(appClass), nil); hwnd != 0 {
				win.PostMessage(hwnd, wmShow, 0, 0)
				return nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		return diag.New(diag.Instance, "HShell 已在启动或退出，请稍后再试")
	}
	if err != nil {
		return err
	}
	// Acquire the same mutex as the pre-MSI releases before reading any old
	// files. A second launch only restores the first window.
	if root == "" {
		root, err = installedData()
		if err != nil {
			return err
		}
	}
	log, logErr := startCrashLog(root)
	a, err := newDesktop(root)
	if err != nil {
		log.finish("")
		return err
	}
	if logErr != nil {
		a.crashNotice = "无法启用崩溃日志，请检查数据目录中的 crashes 文件夹和写入权限"
	} else if log.previous {
		a.crashNotice = "上次运行未正常结束，可在“帮助 → 打开崩溃日志目录”查看记录"
	}
	a.sounds.player.play = a.playNotification
	err = a.run(true, true)
	var unexpected string
	if err != nil {
		unexpected = "Desktop error " + string(diag.Of(err, diag.Window))
	} else if !a.closing {
		unexpected = "WM_QUIT without a close request"
	}
	err = a.updates.finishOnExit(a.closing, err)
	log.finish(unexpected)
	return err
}

// Only an explicit choice can start a verified update. A normal exit after
// "Later", an unexpected WM_QUIT and an error all discard the staged file.
func (u *updateUI) finishOnExit(closing bool, err error) error {
	if u.pending == nil {
		return err
	}
	defer u.pending.Close()
	if err != nil || !closing || !(u.installNow || u.installOnExit) {
		return err
	}
	return u.pending.Install(u.installNow)
}
func newDesktop(root string) (*desktop, error) {
	book, err := profiles.Load(filepath.Join(root, "connections.json"))
	if err != nil {
		return nil, err
	}
	prefs, prefErr := readPrefs(root)
	a := &desktop{root: root, process: localProcess(), inst: win.GetModuleHandle(nil), book: book, profiles: book.List(), prefs: prefs, savedPrefs: prefs, prefsError: prefErr,
		updates: updateUI{lookup: update.Latest},
		fields:  map[string]*field{}, work: make(chan func(), 256), done: make(chan struct{})}
	a.updates.download = a.downloadUpgrade
	a.remote = remote.New(book, a.dispatchRemote)
	a.remote.SetIdleTimeout(time.Duration(prefs.IdleMinutes) * time.Minute)
	a.remote.SetTransferLimit(prefs.TransferLimit)
	return a, nil
}

func (a *desktop) run(show, withTray bool) error {
	if err := a.create(); err != nil {
		return err
	}
	defer a.shutdown()
	if a.crashNotice != "" {
		a.toast(a.crashNotice, true)
	}
	a.warn(a.prefsError)
	hwnd := a.hwnd
	if withTray {
		if missed := update.Cleanup(a.root, version); missed != "" && a.notice == "" {
			a.toast("上次更新到 v"+missed+" 未完成，当前仍为 v"+version+"。请在“帮助 → 检查更新”中重试。", true)
			win.SetTimer(a.hwnd, toastTimer, 8500, 0)
		}
		t, err := tray.Start(func() { win.PostMessage(hwnd, wmShow, 0, 0) }, func() { win.PostMessage(hwnd, wmHide, 0, 0) }, func() { win.PostMessage(hwnd, win.WM_CLOSE, 0, 0) })
		if err == nil {
			a.tray = t
		}
	}
	if show {
		win.ShowWindow(hwnd, win.SW_SHOWNORMAL)
		win.UpdateWindow(hwnd)
		a.checkAtStartup()
	}
	// PeekMessageW can call our window procedure before writing the MSG.
	// Keep the buffer on the desktop, off the movable Go callback stack.
	msg := &a.message
	for {
		ok := a.nextMessage()
		if ok < 0 {
			return diag.New(diag.Window, "Windows 消息队列已关闭")
		}
		if ok == 0 {
			break
		}
		if (msg.Message == win.WM_KEYDOWN || msg.Message == win.WM_SYSKEYDOWN) && a.key(int(msg.WParam), msg.HWnd) {
			continue
		}
		win.TranslateMessage(msg)
		win.DispatchMessage(msg)
	}
	return nil
}

var waitForMessages = user.NewProc("MsgWaitForMultipleObjectsEx")

// A work item remains runnable until the UI consumes it. A signal is only
// a wakeup, not the count of pending callbacks. Windows can coalesce signals
// or process posted messages inside another modal loop.
func (a *desktop) nextMessage() int32 {
	m := &a.message
	const allInput, inputAvailable = 0x04ff, 0x0004
	for {
		if a.updates.askInstall {
			a.offerInstall()
		}
		// Alternate native input/paint with work packets during long streams.
		if len(a.work) > 0 && m.Message != wmWork && !a.closing {
			*m = win.MSG{HWnd: a.hwnd, Message: wmWork}
			return 1
		}
		// Limit filtered peeks: a continuous stream of priority messages
		// must not starve posted commands (including tray show/quit).
		if len(a.work) > 0 && m.Message == wmWork && !a.closing && a.priorityTurns < 8 {
			// Keyboard messages go ahead of routine notifications from
			// IMEs and other helper windows sharing this desktop thread.
			if win.PeekMessage(m, 0, win.WM_KEYFIRST, win.WM_KEYLAST, win.PM_REMOVE) ||
				win.PeekMessage(m, 0, win.WM_MOUSEFIRST, win.WM_MOUSELAST, win.PM_REMOVE) ||
				win.PeekMessage(m, 0, win.WM_TIMER, win.WM_TIMER, win.PM_REMOVE) ||
				win.PeekMessage(m, 0, win.WM_PAINT, win.WM_PAINT, win.PM_REMOVE) {
				if m.Message == win.WM_QUIT {
					return 0
				}
				a.priorityTurns++
				return 1
			}
		}
		a.priorityTurns = 0
		if win.PeekMessage(m, 0, 0, 0, win.PM_REMOVE) {
			if m.Message == win.WM_QUIT {
				return 0
			}
			return 1
		}
		if len(a.work) > 0 && !a.closing {
			*m = win.MSG{HWnd: a.hwnd, Message: wmWork}
			return 1
		}
		// Auto-reset event + standard Windows messages. No polling or
		// repeating watchdog timer is needed when both queues are empty.
		h := a.wake
		result, _, _ := waitForMessages.Call(1, uintptr(unsafe.Pointer(&h)), 0xffffffff, allInput, inputAvailable)
		if result != 0 && result != 1 {
			return -1
		}
	}
}

func (a *desktop) create() error {
	dpi := max(96, win.GetDpiForWindow(win.GetDesktopWindow()))
	large, small := a.windowIcon(iconBig, dpi), a.windowIcon(iconSmall, dpi)
	if large == 0 {
		// Shared system fallback is never stored in the owned icon cache.
		h, _, _ := user.NewProc("LoadIconW").Call(0, 32512)
		large = win.HICON(h)
	}
	name := wide(appClass)
	wc := win.WNDCLASSEX{Style: win.CS_DBLCLKS, LpfnWndProc: windowCallback, HInstance: a.inst,
		HCursor: systemCursor(32512), HIcon: large, HIconSm: small, LpszClassName: name}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	if win.RegisterClassEx(&wc) == 0 {
		code := win.GetLastError()
		a.icons.close()
		return diag.Errorf(diag.Window, "无法注册窗口类 (%d)", code)
	}
	currentDesktop = a
	a.c.dpi = 96
	var area win.RECT
	if ok, _, _ := user.NewProc("SystemParametersInfoW").Call(0x30, 0, uintptr(unsafe.Pointer(&area)), 0); ok == 0 {
		area.Right = win.GetSystemMetrics(win.SM_CXSCREEN)
		area.Bottom = win.GetSystemMetrics(win.SM_CYSCREEN)
	}
	w, h := min(int32(1380*dpi/96), area.Right-area.Left-26), min(int32(860*dpi/96), area.Bottom-area.Top-24)
	x, y := (area.Right+area.Left-w)/2, (area.Bottom+area.Top-h)/2
	hwnd := win.CreateWindowEx(0, name, wide(brand.DisplayName), win.WS_OVERLAPPEDWINDOW|win.WS_CLIPCHILDREN, x, y, w, h, 0, 0, a.inst, nil)
	if hwnd == 0 {
		code := win.GetLastError()
		currentDesktop = nil
		a.unregister()
		return diag.Errorf(diag.Window, "无法创建窗口 (%d)", code)
	}
	a.hwnd = hwnd
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		win.DestroyWindow(hwnd)
		currentDesktop = nil
		a.unregister()
		return diag.Errorf(diag.Window, "无法创建窗口通知事件: %w", err)
	}
	a.wake = event
	a.c.dpi = max(96, int(win.GetDpiForWindow(hwnd)))
	a.setWindowIcons(uint32(a.c.dpi))
	a.installMenu()
	a.ready = true
	a.styleFrame()
	win.DragAcceptFiles(hwnd, true)
	return nil
}

func (a *desktop) shutdown() {
	a.files.cancelWork()
	if a.stopping.Swap(true) {
		return
	}
	close(a.done)
	a.disposePanels()
	a.sounds.player.clear()
	a.wakeMu.Lock()
	if a.wake != 0 {
		windows.CloseHandle(a.wake)
		a.wake = 0
	}
	a.wakeMu.Unlock()
	if a.updates.cancel != nil {
		a.updates.cancel()
	}
	a.tray.Close()
	for _, t := range a.tabs {
		t.close()
	}
	a.remote.Shutdown()
	a.finishRecording()
	a.frame.release()
	a.c.close()
	currentDesktop = nil
	a.unregister()
}

func (a *desktop) post(fn func()) {
	if a.stopping.Load() {
		return
	}
	select {
	case a.work <- fn:
		a.signalWork()
	case <-a.done:
	}
}

func (a *desktop) signalWork() {
	a.wakeMu.Lock()
	defer a.wakeMu.Unlock()
	if a.wake != 0 {
		windows.SetEvent(a.wake)
		// Native file pickers and menus cannot wait on the application event.
		if a.nativeLoops.Load() > 0 {
			win.PostMessage(a.hwnd, wmWork, 0, 0)
		}
	}
}

func (a *desktop) nativeLoop() func() {
	a.nativeLoops.Add(1)
	return func() { a.nativeLoops.Add(-1) }
}

func (a *desktop) invalidate() {
	if a.ready && !a.hidden && !a.closing {
		win.InvalidateRect(a.hwnd, nil, false)
	}
}
func (a *desktop) schedule()       { a.scheduleFrame(false) }
func (a *desktop) scheduleOutput() { a.scheduleFrame(true) }
func (a *desktop) scheduleFrame(output bool) {
	if a.frameQueued {
		a.onlyOutput = a.onlyOutput && output
		return
	}
	a.onlyOutput = output
	if a.hidden || a.closing {
		return
	}
	a.frameQueued = win.SetTimer(a.hwnd, drawTimer, 22, 0) != 0
	if !a.frameQueued {
		a.invalidate()
	}
}
func (a *desktop) toast(s string, bad bool) {
	if len(s) > 768 {
		s = s[:768] + "…"
	}
	a.notice = s
	a.badNotice = bad
	delay := uint32(2100)
	if bad {
		delay = 4800
	}
	win.SetTimer(a.hwnd, toastTimer, delay, 0)
	a.invalidate()
}
func (a *desktop) warn(err error) {
	if err != nil {
		a.problem(diag.Of(err, diag.Other), err.Error())
	}
}
func (a *desktop) confirm(title, question string) bool {
	defer a.nativeLoop()()
	return win.MessageBox(a.hwnd, wide(question), wide(title+" · HShell"), win.MB_YESNO|win.MB_ICONQUESTION|win.MB_DEFBUTTON2|win.MB_SETFOREGROUND) == win.IDYES
}
func (a *desktop) visibility(visible bool) {
	a.mouseLeave()
	a.hidden = !visible
	if !visible {
		a.hidePanels(true)
	}
	if !visible {
		// The image surfaces are cheap to rebuild when the user restores the window.
		if !a.painting {
			a.c.release()
			a.c.harbor.release()
			a.c.releaseLogos()
			a.detachCommandFont()
			a.c.releaseGrid()
			for _, tab := range a.tabs {
				tab.colors = colorGrid{}
				if tab.keywords != nil {
					tab.keywords.marks = nil
					tab.keywords.valid = false
				}
			}
		}
		win.KillTimer(a.hwnd, sampleTimer)
		win.KillTimer(a.hwnd, drawTimer)
		a.frameQueued = false
		return
	}
	a.invalidate()
	win.SetTimer(a.hwnd, sizeTimer, 75, 0)
	a.queueMonitorRefresh(100)
}
func (a *desktop) show() {
	if win.IsIconic(a.hwnd) {
		win.ShowWindow(a.hwnd, win.SW_RESTORE)
	} else {
		win.ShowWindow(a.hwnd, win.SW_SHOW)
	}
	win.SetForegroundWindow(a.hwnd)
	a.visibility(true)
}
func (a *desktop) hide() {
	if !a.tray.Available() {
		a.problem(diag.Tray, "系统托盘暂不可用，请使用窗口最小化按钮")
		return
	}
	a.visibility(false)
	win.ShowWindow(a.hwnd, win.SW_HIDE)
}
func (a *desktop) quit() {
	if a.closing || a.exiting {
		return
	}
	a.exiting = true
	defer func() { a.exiting = false }()
	if d := a.modal; d != nil && d.busy && d.doc != nil {
		a.problem(diag.Saving, "正在保存文件，请稍后退出")
		return
	}
	if a.unsavedDocument() && !a.confirm("退出 HShell", "当前文件有尚未保存的修改，确定放弃修改并退出吗？") {
		return
	}
	// The update dialog already describes the affected sessions and transfers.
	if n := a.remote.Count(); n > 0 && !a.updates.installNow {
		if a.hidden {
			a.show()
		}
		if !a.confirm("退出", fmt.Sprintf("当前有 %d 个 SSH 会话。退出将断开会话并停止未完成的传输。\n\n确定退出 HShell 吗？", n)) {
			return
		}
	}
	a.closing = true
	a.savePrefs()
	win.DestroyWindow(a.hwnd)
}

// BeginPaint can synchronously re-enter Go (e.g. WM_ERASEBKGND). Keep
// Windows' output buffer at a stable address even if that callback grows
// the Go stack. Each nested paint needs its own BeginPaint/EndPaint pair.
func withWindowPaint(hwnd win.HWND, draw func(win.HDC, win.RECT)) {
	var ps win.PAINTSTRUCT
	var pin runtime.Pinner
	pin.Pin(&ps)
	defer pin.Unpin()
	if dc := win.BeginPaint(hwnd, &ps); dc != 0 {
		defer win.EndPaint(hwnd, &ps)
		draw(dc, ps.RcPaint)
	}
}

func dispatchWindow(hwnd win.HWND, msg uint32, w, l uintptr) uintptr {
	a := currentDesktop
	if a == nil {
		return win.DefWindowProc(hwnd, msg, w, l)
	}
	if msg == win.WM_GETMINMAXINFO {
		// Only write the two minimum dimensions in the Windows-owned structure.
		if l != 0 {
			sz := win.POINT{X: min(a.c.px(860), win.GetSystemMetrics(win.SM_CXSCREEN)), Y: min(a.c.px(600), win.GetSystemMetrics(win.SM_CYSCREEN))}
			moveMemory.Call(l+unsafe.Offsetof(win.MINMAXINFO{}.PtMinTrackSize), uintptr(unsafe.Pointer(&sz)), unsafe.Sizeof(sz))
		}
		return 0
	}
	if !a.ready || hwnd != a.hwnd {
		return win.DefWindowProc(hwnd, msg, w, l)
	}
	if a.captionBar.custom {
		if result, handled := a.captionBar.message(a, hwnd, msg, w, l); handled {
			return result
		}
	}
	x, y := a.c.logical(int32(int16(l))), a.c.logical(int32(int16(l>>16)))
	switch msg {
	case win.WM_GETICON:
		// A caller can request an icon for a different monitor. Use a
		// bounded set of standard scales; zero requests the current DPI.
		dpi := a.icons.dpi
		if l >= 96 && l <= 480 && l%24 == 0 {
			dpi = uint32(l)
		}
		if h := a.windowIcon(w, dpi); h != 0 {
			return uintptr(h)
		}
		return win.DefWindowProc(hwnd, msg, w, l)
	case wmShow:
		a.show()
	case wmHide:
		a.hide()
	case wmWork:
		select {
		case fn := <-a.work:
			if !a.closing {
				fn()
			}
		default:
		}
	case win.WM_CLOSE:
		a.quit()
	case win.WM_DESTROY:
		a.ready = false
		win.PostQuitMessage(0)
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		withWindowPaint(hwnd, a.paint)
	case win.WM_NCCALCSIZE:
		result := win.DefWindowProc(hwnd, msg, w, l)
		if a.frame.brush != 0 && l != 0 && !win.IsIconic(hwnd) {
			// Windows puts a bright, one-pixel system separator below an
			// owner-drawn menu. Give that pixel to our toolbar instead.
			// Both NCCALCSIZE_PARAMS and RECT start with the client rect.
			var bounds win.RECT
			moveMemory.Call(uintptr(unsafe.Pointer(&bounds)), l, unsafe.Sizeof(bounds))
			if bounds.Bottom > bounds.Top {
				bounds.Top--
				moveMemory.Call(l+unsafe.Offsetof(bounds.Top), uintptr(unsafe.Pointer(&bounds.Top)), unsafe.Sizeof(bounds.Top))
			}
		}
		return result
	case win.WM_SETTINGCHANGE, win.WM_THEMECHANGED, win.WM_SYSCOLORCHANGE:
		a.frame.palette = nil
		a.invalidate()
		return win.DefWindowProc(hwnd, msg, w, l)
	case wmDPIChanged:
		a.mouseLeave()
		if l == 0 {
			return 0
		}
		a.setWindowIcons(uint32(uint16(w)))
		a.frame.palette = nil
		var bounds win.RECT
		moveMemory.Call(uintptr(unsafe.Pointer(&bounds)), l, unsafe.Sizeof(bounds))
		win.SetWindowPos(hwnd, 0, bounds.Left, bounds.Top, bounds.Right-bounds.Left, bounds.Bottom-bounds.Top, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
		a.invalidate()
	case win.WM_SIZE:
		a.mouseLeave()
		if w == 1 /* SIZE_MINIMIZED */ {
			a.visibility(false)
		} else {
			if a.hidden && win.IsWindowVisible(hwnd) {
				a.visibility(true)
			}
			a.invalidate()
			win.SetTimer(hwnd, sizeTimer, 75, 0)
		}
	case win.WM_SETFOCUS, win.WM_KILLFOCUS:
		a.invalidate()
	case win.WM_CTLCOLOREDIT, win.WM_CTLCOLORSTATIC:
		if r := a.editColor(win.HWND(l), win.HDC(w)); r != 0 {
			return r
		}
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_ENTERMENULOOP, win.WM_ENTERSIZEMOVE:
		a.nativeLoops.Add(1)
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_EXITMENULOOP, win.WM_EXITSIZEMOVE:
		a.nativeLoops.Add(-1)
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_INITMENUPOPUP:
		a.refreshMenu(win.HMENU(w), int(uint16(l)))
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_DRAWITEM, win.WM_MEASUREITEM, win.WM_MENUCHAR:
		if result, ok := a.menuBarMessage(msg, w, l); ok {
			return result
		}
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_SYSCOMMAND:
		if w&0xfff0 == sysAbout {
			a.command(cmdAbout)
			return 0
		}
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_COMMAND:
		if l == 0 && uint16(w>>16) == 0 {
			a.command(int(uint16(w)))
			return 0
		}
		if uint16(w>>16) == win.EN_CHANGE {
			a.changed(win.HWND(l))
		}
	case win.WM_CHAR:
		a.character(uint16(w))
	case 0x10d: // WM_IME_STARTCOMPOSITION
		a.positionIME()
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_LBUTTONDOWN, win.WM_LBUTTONDBLCLK, win.WM_LBUTTONUP, win.WM_MOUSEMOVE, win.WM_RBUTTONUP, win.WM_MBUTTONUP:
		a.pointer(msg, x, y)
	case win.WM_MOUSEHOVER:
		a.hoverTab(x, y)
	case win.WM_MOUSELEAVE:
		a.mouseLeave()
	case win.WM_ACTIVATE, win.WM_CANCELMODE:
		if a.floatFiles != nil && msg == win.WM_ACTIVATE && uint16(w) != 0 {
			a.fileFocus = false
		}
		if msg == win.WM_CANCELMODE || uint16(w) == 0 {
			a.mouseLeave()
		}
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_CAPTURECHANGED:
		a.stopSelectionScroll()
		a.drag = ""
	case win.WM_MOUSEWHEEL:
		p := win.POINT{X: int32(int16(l)), Y: int32(int16(l >> 16))}
		win.ScreenToClient(hwnd, &p)
		a.wheel(a.c.logical(p.X), a.c.logical(p.Y), int(int16(w>>16)))
	case win.WM_SETCURSOR:
		if uint16(l) == 1 && a.hoverCursor != 0 {
			win.SetCursor(a.hoverCursor)
			return 1
		}
		return win.DefWindowProc(hwnd, msg, w, l)
	case win.WM_DROPFILES:
		a.drop(win.HDROP(w))
	case win.WM_TIMER:
		win.KillTimer(hwnd, w)
		switch w {
		case drawTimer:
			a.frameQueued = false
			if a.onlyOutput && a.canPaintOutput() {
				update := a.outputRect()
				win.InvalidateRect(hwnd, &update, false)
			} else {
				a.invalidate()
			}
		case sampleTimer:
			a.pollSamples()
		case toastTimer:
			a.notice = ""
			a.invalidate()
		case sizeTimer:
			a.resizeTerminal()
		case reloadTimer:
			a.reloadFiles()
		case selectionTimer:
			a.scrollArmed = false
			a.selectionScroll(true)
		case copyTimer:
			a.copied = false
			a.invalidate()
		case prefsTimer:
			a.savePrefs()
		case soundTimer:
			a.flushBatchSound()
		}
	default:
		return win.DefWindowProc(hwnd, msg, w, l)
	}
	return 0
}

func (a *desktop) canPaintOutput() bool {
	return a.active.online() && a.active.term != nil && a.modal == nil && !a.active.finding &&
		a.notice == "" && a.loc.term.h > 58 && a.c.dc != 0 && a.ready && !a.hidden && !a.closing
}
func (a *desktop) outputRect() win.RECT {
	r := a.loc.term
	if len(a.views) > 0 {
		r = a.paneRegion
	}
	r.h -= 44
	return a.c.bounds(r)
}

// The terminal can receive thousands of lines per second. Reuse the already
// painted file tree and monitor until they actually change. Windows merges
// update regions, so any simultaneous full repaint takes the normal path.
func (a *desktop) paint(dc win.HDC, invalid win.RECT) {
	if a.painting || a.hidden {
		return
	}
	a.painting = true
	defer func() { a.painting = false }()
	var r win.RECT
	win.GetClientRect(a.hwnd, &r)
	dpi := max(96, int(win.GetDpiForWindow(a.hwnd)))
	if a.canPaintOutput() && a.c.w == r.Right && a.c.h == r.Bottom && a.c.dpi == dpi && invalid == a.outputRect() {
		box := a.loc.term
		box.h -= 44
		theme := schemes[a.prefs.Theme]
		if len(a.views) > 0 {
			a.paintPanes(theme, false)
		} else {
			a.c.fill(box, theme.bg)
			a.drawOutput(a.loc.term, theme)
		}
		a.drawTabMenu()
		win.BitBlt(dc, invalid.Left, invalid.Top, invalid.Right-invalid.Left, invalid.Bottom-invalid.Top, a.c.dc, invalid.Left, invalid.Top, win.SRCCOPY)
		return
	}
	if !a.c.size(dc, r.Right, r.Bottom, dpi) {
		return
	}
	a.w = a.c.logical(r.Right)
	a.h = a.c.logical(r.Bottom)
	a.render()
	win.BitBlt(dc, 0, 0, r.Right, r.Bottom, a.c.dc, 0, 0, win.SRCCOPY)
}

func (a *desktop) render() {
	a.styleFrame()
	a.prepareFonts()
	clear(a.areas)
	a.areas = a.areas[:0]
	a.loc = layout{}
	for _, f := range a.fields {
		f.visible = false
	}
	a.nextChallenge()
	a.drawFrame()
	a.renderPanels()
	if a.modal != nil {
		clear(a.areas)
		a.areas = a.areas[:0]
		a.paintDialog = true
		a.drawDialog()
		a.paintDialog = false
	}
	if a.notice != "" {
		c := &a.c
		w := min(a.w-76, max(180, c.measure(a.notice, 13, normal)+54))
		r := rect{(a.w - w) / 2, 55, w, 38}
		if a.modal != nil {
			r.y = max(4, a.loc.modal.y-45)
		}
		c.box(r, white, border, 8)
		icon, tint := "CheckCircle2", green
		if a.badNotice {
			icon, tint = "TriangleAlert", red
			if a.modal == nil && a.lastCode != "" {
				a.area("error-notice", r, "查看错误码与排查方法", a.errorGuide)
			}
		}
		if a.modal == nil && a.notice == a.updates.notification() {
			icon, tint = "ArrowDownToLine", blue
			a.area("update-notice", r, "查看新版改动", a.about)
		}
		c.symbol(rect{r.x + 12, r.y + 10, 18, 18}, icon, tint)
		c.text(rect{r.x + 39, r.y, r.w - 50, r.h}, a.notice, 13, normal, textColor, left)
	}
	a.drawTabMenu()
	a.commitFields()
}
