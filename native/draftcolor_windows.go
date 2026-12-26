package main

import (
	"syscall"
	"unsafe"

	"github.com/lxn/win"
)

var (
	hideEditCaret = user.NewProc("HideCaret")
	showEditCaret = user.NewProc("ShowCaret")
)

// The EDIT remains the sole owner of text, undo, selection and the IME. Use
// its own UTF-16 coordinates, never an estimate from terminal grid widths.
// Only repaint plain ASCII spans whose exact extents match the native layout.
// Complex glyphs, a selection, composition and large pastes stay native.
func (a *desktop) paintDraft(f *field, dc win.HDC, bounds win.RECT, n int) {
	const maxDraft = 512
	if n < 1 || n > maxDraft || f.font == 0 || f.composing {
		return
	}
	hwnd := f.hwnd
	caret := win.SendMessage(hwnd, win.EM_GETSEL, 0, 0)
	if uint16(caret) != uint16(caret>>16) {
		return
	}
	var raw [maxDraft + 1]uint16
	count, _, _ := sendWide.Call(uintptr(hwnd), win.WM_GETTEXT, maxDraft+1, uintptr(unsafe.Pointer(&raw[0])))
	defer clear(raw[:])
	if count != uintptr(n) {
		return
	}
	var text [maxDraft]byte
	var tags [maxDraft]paintRole
	for i, ch := range raw[:n] {
		if ch < 32 {
			return
		}
		if ch > 126 {
			text[i] = 0x80
		} else {
			text[i] = byte(ch)
		}
	}
	paintCommand(text[:n], tags[:n])
	pos := func(index int) (x, y int32) {
		p := win.SendMessage(hwnd, win.EM_POSFROMCHAR, uintptr(index), 0)
		return int32(int16(p)), int32(int16(p >> 16))
	}
	if win.GetFocus() == hwnd {
		if ok, _, _ := hideEditCaret.Call(uintptr(hwnd)); ok != 0 {
			defer showEditCaret.Call(uintptr(hwnd))
		}
	}
	saved := win.SaveDC(dc)
	if saved == 0 {
		return
	}
	defer win.RestoreDC(dc, saved)
	win.SelectObject(dc, win.HGDIOBJ(f.font))
	win.SetBkColor(dc, bgr(f.bg))
	palette := schemes[a.prefs.Theme].tints
	for i := 0; i < n; {
		r := tags[i]
		if r == plainText || text[i] >= 128 {
			i++
			continue
		}
		from := i
		for i < n && tags[i] == r && text[i] < 128 {
			i++
		}
		x, y := pos(from)
		if x < 0 || x >= bounds.Right || y < 0 {
			continue
		}
		var sz win.SIZE
		if !win.GetTextExtentPoint32(dc, &raw[from], int32(i-from), &sz) {
			continue
		}
		if i < n {
			end, top := pos(i)
			if end != x+sz.CX || top != y {
				continue
			}
		}
		cut := win.RECT{Left: x, Top: y, Right: min(x+sz.CX, bounds.Right), Bottom: min(y+sz.CY, bounds.Bottom)}
		win.SetTextColor(dc, bgr(palette[r]))
		const opaqueClipped = 2 | 4
		syscall.SyscallN(extText.Addr(), uintptr(dc), uintptr(x), uintptr(y), opaqueClipped, uintptr(unsafe.Pointer(&cut)), uintptr(unsafe.Pointer(&raw[from])), uintptr(i-from), 0)
	}
}
