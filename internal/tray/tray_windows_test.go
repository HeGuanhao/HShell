package tray

import (
	"os"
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

func TestMenu(t *testing.T) {
	icon, events := callbacks()
	icon.choose(0) // Dismissed without making a choice.
	for i := 1; i <= 3; i++ {
		icon.choose(uintptr(i))
		expect(t, events, i)
	}
}

// Requires an interactive Windows session running Explorer. The optional test
// registers its own short-lived tray icon and targets only its message window.
func TestTrayLifecycle(t *testing.T) {
	if os.Getenv("HSHELL_TRAY_TEST") != "1" {
		t.Skip("set HSHELL_TRAY_TEST=1 on a Windows desktop")
	}
	cb, events := callbacks()
	icon, err := Start(cb.show, cb.hide, cb.quit)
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
	}{Window: icon.hwnd.Load(), ID: 1}
	ident.Size = uint32(unsafe.Sizeof(ident))
	var rect [4]int32
	getRect := windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconGetRect")
	result, _, _ := getRect.Call(uintptr(unsafe.Pointer(&ident)), uintptr(unsafe.Pointer(&rect)))
	if int32(result) < 0 {
		t.Fatalf("Shell_NotifyIconGetRect HRESULT %#x", uint32(result))
	}
	t.Log("Notification icon registered")
	postMessage.Call(icon.hwnd.Load(), wmTray, 1, wmLButtonUp)
	expect(t, events, 1)
	icon.Close()
	if icon.Available() || icon.hwnd.Load() != 0 {
		t.Fatal("notification window survived shutdown")
	}
}
