package main

import (
	"strings"
	"unicode"
	"unicode/utf16"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var (
	controls       = windows.NewLazySystemDLL("comctl32.dll")
	subclass       = controls.NewProc("SetWindowSubclass")
	removeSubclass = controls.NewProc("RemoveWindowSubclass")
	nextEdit       = controls.NewProc("DefSubclassProc")
	sendWide       = user.NewProc("SendMessageW")
	editCallback   uintptr
)

func init() { editCallback = windows.NewCallback(dispatchEdit) }

// Keep the native Windows edit control for IME, selection and accessibility.
// Add a readable cue on dark themes and the terminal mouse shortcuts.
func dispatchEdit(hwnd win.HWND, msg uint32, w, l, id, ref uintptr) uintptr {
	forward := func() uintptr {
		r, _, _ := nextEdit.Call(uintptr(hwnd), uintptr(msg), w, l)
		return r
	}
	if msg == win.WM_NCDESTROY {
		removeSubclass.Call(uintptr(hwnd), editCallback, id)
		return forward()
	}
	a := currentDesktop
	if a == nil || !a.ready || a.closing {
		return forward()
	}
	key := a.fieldKey(hwnd)
	f := a.fields[key]
	if f == nil {
		return forward()
	}
	switch msg {
	case win.WM_SETFOCUS:
		if key == "command" || key == "query" {
			a.fileFocus = false
		}
		a.invalidate()
	case win.WM_KILLFOCUS:
		if key == "path" {
			a.files.editingPath = false
		}
		a.invalidate()
	case win.WM_PASTE:
		if key == "command" {
			a.pasteCommand(hwnd)
			return 0
		}
	case win.WM_RBUTTONUP:
		if key == "command" && !keyDown(win.VK_SHIFT) {
			win.SetFocus(hwnd)
			a.pasteCommand(hwnd)
			return 0
		}
	case win.WM_LBUTTONDBLCLK:
		result := forward()
		if key == "command" {
			var start, end uint32
			sendWide.Call(uintptr(hwnd), win.EM_GETSEL, uintptr(unsafe.Pointer(&start)), uintptr(unsafe.Pointer(&end)))
			value := utf16.Encode([]rune(a.value(key)))
			if end > start && int(end) <= len(value) {
				if word := strings.TrimSpace(string(utf16.Decode(value[start:end]))); word != "" {
					a.copy(word)
				}
			}
		}
		return result
	case 0x10d: // WM_IME_STARTCOMPOSITION
		f.composing = true
		win.InvalidateRect(hwnd, nil, true)
	case 0x10e: // WM_IME_ENDCOMPOSITION
		f.composing = false
		win.InvalidateRect(hwnd, nil, true)
	case win.WM_LBUTTONUP, win.WM_KEYUP, win.EM_SETSEL:
		result := forward()
		if f.colored && !f.composing {
			win.InvalidateRect(hwnd, nil, false)
		}
		return result
	case win.WM_PAINT, 0x318, 0x317: // WM_PRINTCLIENT and WM_PRINT
		result := forward()
		// WM_PRINT asks the control to paint with WM_PRINTCLIENT.
		if msg == 0x317 || f.composing || f.cue == "" {
			return result
		}
		n := int(win.SendMessage(hwnd, win.WM_GETTEXTLENGTH, 0, 0))
		if n > 0 && !f.colored {
			return result
		}
		dc := win.HDC(w)
		if dc == 0 {
			dc = win.GetDC(hwnd)
			if dc == 0 {
				return result
			}
			defer win.ReleaseDC(hwnd, dc)
		}
		var bounds win.RECT
		win.GetClientRect(hwnd, &bounds)
		if n > 0 {
			a.paintDraft(f, dc, bounds, n)
			return result
		}
		size := 12
		if key == "quick" {
			size = 14
		}
		c := &a.c
		if p := a.floatFiles; p != nil && a.renderingPanel != p && (key == "path" || key == "filter") {
			c = &p.c
		}
		previous := win.SelectObject(dc, win.HGDIOBJ(c.font(size, normal)))
		oldMode := win.SetBkMode(dc, win.TRANSPARENT)
		shade := ink(0x96abc5)
		if f.bg == white {
			shade = 0x788da7
		}
		if key == "command" || key == "query" {
			shade = schemes[a.prefs.Theme].sub
		}
		old := win.SetTextColor(dc, bgr(shade))
		bounds.Left += c.px(2)
		win.DrawTextEx(dc, wide(f.cue), -1, &bounds, win.DT_SINGLELINE|win.DT_VCENTER|win.DT_END_ELLIPSIS|win.DT_NOPREFIX, nil)
		win.SetTextColor(dc, old)
		win.SetBkMode(dc, oldMode)
		win.SelectObject(dc, previous)
		return result
	}
	return forward()
}
func (a *desktop) pasteCommand(hwnd win.HWND) {
	content, err := clip.get(a.hwnd)
	if err != nil {
		a.warn(err)
		return
	}
	a.insertCommand(hwnd, content)
}

func (a *desktop) selectionToCommand() {
	if !a.active.online() || !a.active.selection {
		return
	}
	hwnd := a.fieldsHandle("command")
	if hwnd == 0 {
		return
	}
	a.focus("command")
	a.insertCommand(hwnd, a.active.text())
}

func (a *desktop) insertCommand(hwnd win.HWND, content string) {
	if content == "" {
		return
	}
	if strings.IndexFunc(content, unicode.IsControl) >= 0 {
		a.problem(diag.Input, "命令栏只支持单行内容。多行请在终端内粘贴。")
		return
	}
	if len(content) > 65536 {
		a.problem(diag.Input, "命令过长，请使用文件上传")
		return
	}
	sendWide.Call(uintptr(hwnd), win.EM_REPLACESEL, 1, uintptr(unsafe.Pointer(wide(content))))
}
