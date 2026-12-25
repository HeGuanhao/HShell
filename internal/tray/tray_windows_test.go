package tray

import (
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func callbacks() (*Icon, chan int) {
	events := make(chan int, 4)
	return &Icon{show: func() { events <- 1 }, hide: func() { events <- 2 }, quit: func() { events <- 3 }}, events
}

func expect(t *testing.T, events <-chan int, want int) {
	t.Helper()
	select {
	case event := <-events:
		if event != want {
			t.Fatalf("menu returned %d, want %d", event, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tray callback timed out")
	}
}

func TestTooltipIdentifiesProcess(t *testing.T) {
	tip := tooltip(4294967295)
	data, err := windows.UTF16FromString(tip)
	if err != nil || len(data) > len(notifyData{}.Tip) || !strings.Contains(tip, "HShell 远程终端 · PID 4294967295") || strings.ContainsAny(tip, "@\\/") {
		t.Fatal("tray tooltip must identify the process without including a path", tip)
	}
}

func TestStableIdentityAndRepeatedTaskbar(t *testing.T) {
	id := identity("C:\\app\\HShell.exe")
	if id != identity("c:/APP/HShell.EXE") || id == identity("D:/app/HShell.exe") {
		t.Fatal("unstable or conflicting identity")
	}
	registered := true // Stale registration after abrupt exit.
	var adds, changes, deletes int
	i := &Icon{data: notifyData{Window: 99, ID: 1, Flags: nifGUID, GUID: id}, notify: func(action uintptr, d *notifyData) bool {
		if d.GUID != id || d.Flags&nifGUID == 0 {
			t.Fatal("lost registration identity")
		}
		switch action {
		case nimAdd:
			if registered {
				t.Fatal("duplicate add")
			}
			adds++
			registered = true
		case nimModify:
			changes++
			return registered
		case nimDelete:
			deletes++
			registered = false
		default:
			t.Fatal("unknown operation")
		}
		return true
	}}
	if !i.register(true) || !i.Available() || adds != 1 || deletes != 1 {
		t.Fatal("did not retire stale icon")
	}
	for range 500 {
		if !i.register(false) {
			t.Fatal("refresh failed")
		}
	}
	if adds != 1 || changes != 500 || !registered {
		t.Fatal("repeated notifications must reuse the icon")
	}
	registered = false // Explorer lost the registration.
	if !i.register(false) || adds != 2 || !registered {
		t.Fatal("taskbar recovery failed")
	}
	i.remove()
	i.remove()
	if registered || i.Available() || i.register(false) || deletes != 2 {
		t.Fatal("shutdown re-registered the icon")
	}
}

func TestMenu(t *testing.T) {
	icon, events := callbacks()
	icon.choose(0) // Dismissed without making a choice.
	for i := 1; i <= 3; i++ {
		icon.choose(uintptr(i))
		expect(t, events, i)
	}
}

// Requires an interactive Windows session running Explorer. The optional test
// registers a hidden test icon and targets only its own message window.
func TestTrayLifecycle(t *testing.T) {
	if os.Getenv("HSHELL_TRAY_TEST") != "1" {
		t.Skip("set HSHELL_TRAY_TEST=1 on a Windows desktop")
	}
	cb, events := callbacks()
	hiddenNotify := func(action uintptr, data *notifyData) bool {
		// NIF_STATE + NIS_HIDDEN keeps integration tests out of the tray.
		d := *data
		d.Flags |= 8
		d.State, d.StateMask = 1, 1
		return systemNotify(action, &d)
	}
	icon, err := startWithNotifier(cb.show, cb.hide, cb.quit, hiddenNotify)
	if err != nil {
		t.Fatal(err)
	}
	defer icon.Close()
	if !icon.Available() {
		t.Fatal("Explorer rejected notification icon")
	}
	ident := struct {
		Size   uint32
		Window uintptr
		ID     uint32
		GUID   windows.GUID
	}{Window: icon.hwnd.Load(), ID: 1, GUID: icon.data.GUID}
	ident.Size = uint32(unsafe.Sizeof(ident))
	var rect [4]int32
	getRect := windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconGetRect")
	result, _, _ := getRect.Call(uintptr(unsafe.Pointer(&ident)), uintptr(unsafe.Pointer(&rect)))
	// Some shells do not return a rectangle for a hidden icon.
	if int32(result) < 0 && !hiddenNotify(nimModify, &icon.data) {
		t.Fatal("hidden notification missing")
	}
	t.Log("Notification icon registered")
	if second, err := Start(cb.show, cb.hide, cb.quit); err == nil || second != nil {
		t.Fatal("duplicate owner")
	}
	for range 5 {
		user.NewProc("SendMessageW").Call(icon.hwnd.Load(), icon.taskbarCreated, 0, 0)
		if !icon.Available() {
			t.Fatal("icon missing after taskbar notification")
		}
	}
	postMessage.Call(icon.hwnd.Load(), wmTray, 1, wmLButtonUp)
	expect(t, events, 1)
	icon.Close()
	if icon.Available() || icon.hwnd.Load() != 0 {
		t.Fatal("notification window survived shutdown")
	}
	result, _, _ = getRect.Call(uintptr(unsafe.Pointer(&ident)), uintptr(unsafe.Pointer(&rect)))
	if int32(result) >= 0 || hiddenNotify(nimModify, &icon.data) {
		t.Fatal("registered icon survived shutdown")
	}
}
