package main

import (
	"bytes"
	"strings"
	"testing"
	"unsafe"

	"github.com/lxn/win"
)

func TestDraftColorKeepsNativeEditing(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	p := z.prefs.appearance
	p.comfortable()
	p.CommandColors = true
	z.applyAppearance(p)
	z.render()
	f := z.fields["command"]
	if f == nil || !f.colored || !f.custom {
		t.Fatal("native field not in color mode")
	}
	hwnd := f.hwnd
	capture := func(colored bool) []byte {
		var b bitmap
		if !b.create(z.c.dc, f.area.Right-f.area.Left, f.area.Bottom-f.area.Top) {
			t.Fatal("missing command bitmap")
		}
		defer b.release()
		old := f.colored
		f.colored = colored
		win.SendMessage(hwnd, 0x317, uintptr(b.dc), 4|8)
		f.colored = old
		gdi.NewProc("GdiFlush").Call()
		return bytes.Clone(unsafe.Slice((*byte)(b.data), int(b.w*b.h)*4))
	}
	const draft = "kubectl logs -n prod | grep -i \"中文 ERROR\""
	for i, dpi := range []int{96, 120, 144, 168, 192} {
		z.prefs.Face = i % len(fontChoices)
		z.prefs.Weight = 2
		z.dimensions(1180, 740, dpi)
		z.set("command", draft)
		win.SendMessage(hwnd, win.EM_SETSEL, 9, 9)
		if bytes.Equal(capture(true), capture(false)) {
			t.Errorf("%d DPI color absent", dpi)
		}
		if z.value("command") != draft || win.SendMessage(hwnd, win.EM_GETSEL, 0, 0) != 9|(9<<16) {
			t.Fatal("painting changed caret or command")
		}
		win.SendMessage(hwnd, win.EM_SETSEL, 0, 7)
		if !bytes.Equal(capture(true), capture(false)) || win.SendMessage(hwnd, win.EM_GETSEL, 0, 0) != 7<<16 {
			t.Fatal("selection must be entirely native")
		}
		win.SendMessage(hwnd, win.EM_SETSEL, 0, 0)
		f.composing = true
		if !bytes.Equal(capture(true), capture(false)) {
			t.Fatal("coloring while composing")
		}
		f.composing = false
		z.set("command", "echo "+strings.Repeat("value ", 100))
		if !bytes.Equal(capture(true), capture(false)) {
			t.Fatal("large draft should remain native")
		}
	}
	z.set("command", "echo ")
	z.clipboard.s = "中文 'text'"
	win.SendMessage(hwnd, win.WM_RBUTTONUP, 0, 0)
	capture(true)
	if z.value("command") != "echo 中文 'text'" || z.clipboard.s != "中文 'text'" || win.SendMessage(hwnd, win.EM_CANUNDO, 0, 0) == 0 {
		t.Fatal("right paste, clipboard or undo state changed")
	}
	win.SendMessage(hwnd, win.EM_UNDO, 0, 0)
	if z.value("command") != "echo " {
		t.Fatal("undo failed")
	}
	tab.history.push("printf '从历史填入'")
	z.press(win.VK_UP, hwnd, 0)
	capture(true)
	if z.value("command") != "printf '从历史填入'" {
		t.Fatal("command history lost")
	}
	z.command(cmdCommandColors)
	z.render()
	if f.colored || z.value("command") != "printf '从历史填入'" {
		t.Fatal("toggle changed draft")
	}
}
