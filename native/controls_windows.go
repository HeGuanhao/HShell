package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

type field struct {
	hwnd                                     win.HWND
	area                                     win.RECT
	font                                     win.HFONT
	fg, bg                                   ink
	visible, shown, custom, composing, empty bool
	cue                                      string
	colored                                  bool
}

func (a *desktop) field(key string, r rect, initial, placeholder string, fg, bg ink, style, size int, secret bool) {
	if (a.modal != nil && !a.paintDialog) || r.w <= 0 || r.h <= 0 {
		return
	}
	f := a.fields[key]
	if f == nil {
		var flags uint32 = win.WS_CHILD | win.WS_TABSTOP | win.ES_AUTOHSCROLL
		if secret {
			flags |= win.ES_PASSWORD
		}
		if key == "document" {
			flags = win.WS_CHILD | win.WS_TABSTOP | win.WS_VSCROLL | win.WS_HSCROLL | win.ES_MULTILINE | win.ES_AUTOVSCROLL | win.ES_AUTOHSCROLL | win.ES_WANTRETURN
		}
		if key == "notices" {
			flags = win.WS_CHILD | win.WS_TABSTOP | win.WS_VSCROLL | win.ES_MULTILINE | win.ES_AUTOVSCROLL | win.ES_READONLY
		}
		parent := a.hwnd
		if a.renderingPanel != nil {
			parent = a.renderingPanel.hwnd
		}
		hwnd := win.CreateWindowEx(0, wide("EDIT"), wide(initial), flags, 0, 0, 0, 0, parent, 0, a.inst, nil)
		if hwnd == 0 {
			return
		}
		f = &field{hwnd: hwnd, empty: initial == ""}
		a.fields[key] = f
		ok, _, _ := subclass.Call(uintptr(hwnd), editCallback, 1, 0)
		f.custom = ok != 0
		limit := uintptr(4096)
		if key == "command" || key == "secret" || key == "test-response" || key == "notices" {
			limit = 65536
		}
		if key == "document" || key == "notices" {
			limit = 1<<20 - 1
		}
		if key == "mode" {
			limit = 3
		}
		if key == "query" || key == "filter" || (key == "lookup" && a.modal != nil && a.modal.kind == "errors") {
			limit = 128
		}
		if key == "port" {
			limit = 5
		}
		win.SendMessage(hwnd, win.EM_SETLIMITTEXT, limit, 0)
		win.SendMessage(hwnd, win.EM_SETMARGINS, 3, 0)
	}
	if f.cue != placeholder {
		f.cue = placeholder
		if !f.custom {
			sendWide.Call(uintptr(f.hwnd), 0x1501, 1, uintptr(unsafe.Pointer(wide(placeholder))))
		}
		win.InvalidateRect(f.hwnd, nil, true)
	}
	f.visible = true
	var font win.HFONT
	if key == "command" && a.c.live.spec.size > 0 {
		font = a.c.live.get(&a.c, commandFont).handle
	} else {
		font = a.c.font(size, style)
	}
	if f.font != font {
		f.font = font
		win.SendMessage(f.hwnd, win.WM_SETFONT, uintptr(font), 1)
	}
	colored := key == "command" && a.prefs.CommandColors
	if f.fg != fg || f.bg != bg || f.colored != colored {
		f.colored = colored
		f.fg = fg
		f.bg = bg
		win.InvalidateRect(f.hwnd, nil, true)
	}
	bounds := a.c.bounds(r)
	if bounds != f.area {
		f.area = bounds
		win.SetWindowPos(f.hwnd, 0, bounds.Left, bounds.Top, bounds.Right-bounds.Left, bounds.Bottom-bounds.Top, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
	}
	if !f.shown {
		win.ShowWindow(f.hwnd, win.SW_SHOWNA)
		f.shown = true
	}
}

func (a *desktop) commitFields() {
	for name, f := range a.fields {
		if !f.visible && f.shown {
			if win.GetFocus() == f.hwnd {
				win.SetFocus(a.hwnd)
			}
			win.ShowWindow(f.hwnd, win.SW_HIDE)
			f.shown = false
		}
		if !f.visible && a.modal == nil && isDialogField(name) {
			win.DestroyWindow(f.hwnd)
			delete(a.fields, name)
		}
	}
	if target := a.focusNext; target != "" {
		a.focusNext = ""
		a.focus(target)
	}
}
func isDialogField(name string) bool {
	switch name {
	case "quick", "command", "path", "filter", "query":
		return false
	}
	return true
}
func (a *desktop) focus(key string) {
	if f := a.fields[key]; f != nil && f.shown {
		win.SetFocus(f.hwnd)
		if key != "command" && key != "notices" && key != "document" {
			win.SendMessage(f.hwnd, win.EM_SETSEL, 0, ^uintptr(0))
		}
		return
	}
	if key == "terminal" || key == "" {
		win.SetFocus(a.hwnd)
		return
	}
	a.focusNext = key
}
func (a *desktop) value(key string) string {
	// The connection form reads the selected group through the same
	// interface as its other fields. The dropdown has no writable EDIT.
	if d := a.modal; key == "group" && d != nil && d.kind == "edit" {
		return d.source.Group
	}
	f := a.fields[key]
	if f == nil {
		return ""
	}
	n := int(win.SendMessage(f.hwnd, win.WM_GETTEXTLENGTH, 0, 0))
	if n <= 0 || n > 1<<20 {
		return ""
	}
	b := make([]uint16, n+1)
	sendWide.Call(uintptr(f.hwnd), win.WM_GETTEXT, uintptr(len(b)), uintptr(unsafe.Pointer(&b[0])))
	value := readWide(b)
	if key == "secret" || key == "test-response" {
		clear(b)
	}
	return value
}
func (a *desktop) set(key, s string) {
	if d := a.modal; key == "group" && d != nil && d.kind == "edit" {
		d.source.Group = s
		return
	}
	if f := a.fields[key]; f != nil {
		sendWide.Call(uintptr(f.hwnd), win.WM_SETTEXT, 0, uintptr(unsafe.Pointer(wide(s))))
		win.SendMessage(f.hwnd, win.EM_SETSEL, ^uintptr(0), ^uintptr(0))
		if key == "command" {
			win.SendMessage(f.hwnd, win.EM_SETSEL, uintptr(len(utf16.Encode([]rune(s)))), ^uintptr(0))
		}
	}
}
func (a *desktop) fieldsHandle(key string) win.HWND {
	if f := a.fields[key]; f != nil {
		return f.hwnd
	}
	return 0
}
func (a *desktop) fieldKey(hwnd win.HWND) string {
	for k, f := range a.fields {
		if f.hwnd == hwnd {
			return k
		}
	}
	return ""
}
func (a *desktop) editColor(hwnd win.HWND, dc win.HDC) uintptr {
	f := a.fields[a.fieldKey(hwnd)]
	if f == nil {
		return 0
	}
	win.SetTextColor(dc, bgr(f.fg))
	win.SetBkColor(dc, bgr(f.bg))
	dcBrush.Call(uintptr(dc), uintptr(bgr(f.bg)))
	return uintptr(win.GetStockObject(win.DC_BRUSH))
}
func (a *desktop) changed(hwnd win.HWND) {
	key := a.fieldKey(hwnd)
	if f := a.fields[key]; f != nil && f.custom && f.cue != "" {
		empty := win.SendMessage(hwnd, win.WM_GETTEXTLENGTH, 0, 0) == 0
		if empty != f.empty {
			f.empty = empty
			win.InvalidateRect(hwnd, nil, true)
		}
	}
	switch key {
	case "mode":
		if d := a.modal; d != nil && d.kind == "permissions" && !d.busy {
			if mode, ok := parsePermissions(a.value("mode")); ok {
				d.perm = mode
			}
			a.invalidate()
		}
	case "lookup":
		if a.modal != nil {
			a.modal.top = 0
		}
		a.invalidate()
	case "filter":
		a.filterDirectory(true)
	case "command":
		if f := a.fields[key]; f != nil && f.colored && !f.composing {
			win.InvalidateRect(hwnd, nil, false)
		}
		if t := a.active; t != nil && !t.history.recalling {
			t.history.reset()
		}
	case "query":
		if t := a.active; t != nil && t.finding {
			t.search.set(a.value("query"))
			a.invalidate()
		}
	}
}
func (a *desktop) clearModalFields() {
	for k, f := range a.fields {
		if isDialogField(k) {
			if k == "secret" || k == "test-response" {
				a.set(k, "")
			}
			delete(a.fields, k)
			win.DestroyWindow(f.hwnd)
		}
	}
}

type menuItem struct {
	title   string
	do      func()
	sub     []menuItem
	checked bool
}

func menuAction(title string, fn func()) menuItem      { return menuItem{title: title, do: fn} }
func submenu(title string, items ...menuItem) menuItem { return menuItem{title: title, sub: items} }

// Every command in a native popup, including the nested ones, has a unique
// index. Windows frees attached submenus when the owner menu is destroyed.
func createMenuTree(items []menuItem, actions *[]func()) win.HMENU {
	menu := win.CreatePopupMenu()
	if menu == 0 {
		return 0
	}
	for _, item := range items {
		var flags, id uintptr
		switch {
		case item.title == "":
			flags = menuSeparator
		case len(item.sub) > 0:
			sub := createMenuTree(item.sub, actions)
			if sub == 0 {
				win.DestroyMenu(menu)
				return 0
			}
			flags, id = menuPopup, uintptr(sub)
		case item.do == nil:
			flags = menuGray
		default:
			*actions = append(*actions, item.do)
			id = uintptr(len(*actions))
		}
		if item.checked {
			flags |= menuChecked
		}
		if !appendNative(menu, flags, id, item.title) {
			if flags&menuPopup != 0 {
				win.DestroyMenu(win.HMENU(id))
			}
			win.DestroyMenu(menu)
			return 0
		}
	}
	return menu
}

func (a *desktop) menu(items ...menuItem) {
	defer a.nativeLoop()()
	var actions []func()
	menu := createMenuTree(items, &actions)
	if menu == 0 {
		return
	}
	defer win.DestroyMenu(menu)
	var p win.POINT
	win.GetCursorPos(&p)
	command := int(win.TrackPopupMenu(menu, 0x100|0x80|0x02, p.X, p.Y, 0, a.hwnd, nil))
	if command > 0 && command <= len(actions) && !a.closing {
		actions[command-1]()
	}
}

type clipboard interface {
	put(win.HWND, string) error
	get(win.HWND) (string, error)
}
type systemClipboard struct{}

var clip clipboard = systemClipboard{}
var errClipboard = diag.New(diag.Clipboard, "剪贴板正忙，请重试")

func openClipboard(hwnd win.HWND) bool {
	// Clipboard managers can open the clipboard briefly while processing a
	// change notification. Bound retries to keep the message thread responsive.
	for i := 0; i < 3; i++ {
		if win.OpenClipboard(hwnd) {
			return true
		}
		if i < 2 {
			time.Sleep(4 * time.Millisecond)
		}
	}
	return false
}

func (systemClipboard) put(hwnd win.HWND, s string) error {
	if s == "" {
		return nil
	}
	b, err := windows.UTF16FromString(s)
	if err != nil {
		return err
	}
	h := win.GlobalAlloc(0x42, uintptr(len(b))*2)
	if h == 0 {
		return diag.New(diag.Clipboard, "剪贴板内存不足")
	}
	transferred := false
	defer func() {
		if !transferred {
			win.GlobalFree(h)
		}
	}()
	p := win.GlobalLock(h)
	if p == nil {
		return errClipboard
	}
	copy(unsafe.Slice((*uint16)(p), len(b)), b)
	win.GlobalUnlock(h)
	if !openClipboard(hwnd) {
		return errClipboard
	}
	defer win.CloseClipboard()
	if !win.EmptyClipboard() || win.SetClipboardData(win.CF_UNICODETEXT, win.HANDLE(h)) == 0 {
		return errClipboard
	}
	transferred = true
	return nil
}
func (systemClipboard) get(hwnd win.HWND) (string, error) {
	if !openClipboard(hwnd) {
		return "", errClipboard
	}
	defer win.CloseClipboard()
	h := win.HGLOBAL(win.GetClipboardData(win.CF_UNICODETEXT))
	if h == 0 {
		return "", nil
	}
	length, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalSize").Call(uintptr(h))
	if length > 4<<20 {
		return "", diag.New(diag.Clipboard, "内容过大，请使用文件上传")
	}
	p := win.GlobalLock(h)
	if p == nil {
		return "", errClipboard
	}
	defer win.GlobalUnlock(h)
	return readWide(unsafe.Slice((*uint16)(p), int(length/2))), nil
}
func (a *desktop) copy(s string) {
	if s == "" {
		a.toast("请先选择文本", false)
		return
	}
	if e := clip.put(a.hwnd, s); e != nil {
		a.warn(e)
		return
	}
	a.notify(soundCopy)
	a.toast("已复制到剪贴板", false)
}

func (a *desktop) chooseFiles(title, suggest string, save, multi bool) []string {
	defer a.nativeLoop()()
	b := make([]uint16, 65536)
	if suggest != "" {
		copy(b, utf16.Encode([]rune(suggest)))
	}
	filter := utf16.Encode([]rune("所有文件 (*.*)\x00*.*\x00\x00"))
	of := win.OPENFILENAME{HwndOwner: a.hwnd, LpstrTitle: wide(title), LpstrFile: &b[0], NMaxFile: uint32(len(b)), LpstrFilter: &filter[0], NFilterIndex: 1,
		Flags: win.OFN_EXPLORER | win.OFN_PATHMUSTEXIST | win.OFN_NOCHANGEDIR | win.OFN_HIDEREADONLY}
	of.LStructSize = uint32(unsafe.Sizeof(of))
	// The native picker holds this pointer while its nested message loop
	// invokes our window procedures. A callback can move the calling stack.
	var pin runtime.Pinner
	pin.Pin(&of)
	defer pin.Unpin()
	pin.Pin(of.LpstrTitle)
	pin.Pin(of.LpstrFile)
	pin.Pin(of.LpstrFilter)
	if save {
		// All save flows publish a new file. Avoid asking to overwrite an
		// existing path which cannot safely be replaced by the worker.
		if win.GetSaveFileName(&of) {
			dest := readWide(b)
			if _, err := os.Lstat(dest); err == nil {
				a.problem(diag.Exists, "所选文件已存在，请使用新文件名")
			} else if !errors.Is(err, os.ErrNotExist) {
				a.warn(err)
			} else {
				return []string{dest}
			}
		}
		return nil
	}
	of.Flags |= win.OFN_FILEMUSTEXIST
	if multi {
		of.Flags |= win.OFN_ALLOWMULTISELECT
	}
	if !win.GetOpenFileName(&of) {
		return nil
	}
	var items []string
	for start, i := 0, 0; i < len(b); i++ {
		if b[i] != 0 {
			continue
		}
		if start == i {
			break
		}
		items = append(items, readWide(b[start:i]))
		start = i + 1
	}
	if len(items) < 2 {
		return items
	}
	for i := 1; i < len(items); i++ {
		items[i] = filepath.Join(items[0], items[i])
	}
	return items[1:]
}
func (a *desktop) drop(h win.HDROP) { a.dropPanel(h, &a.c, a.loc.files) }
func (a *desktop) dropPanel(h win.HDROP, c *canvas, files rect) {
	defer win.DragFinish(h)
	if a.modal != nil || a.active == nil || !a.active.online() || a.files.tasks || a.prefs.Folded {
		return
	}
	var where win.POINT
	ok, _, _ := windows.NewLazySystemDLL("shell32.dll").NewProc("DragQueryPoint").Call(uintptr(h), uintptr(unsafe.Pointer(&where)))
	if ok == 0 || !files.in(c.logical(where.X), c.logical(where.Y)) {
		a.toast("请将文件或文件夹拖到文件面板", false)
		return
	}
	n := win.DragQueryFile(h, 0xffffffff, nil, 0)
	if n > remote.MaxFileBatch {
		a.problem(diag.Limit, fmt.Sprintf("请分批上传，每批最多 %d 个文件", remote.MaxFileBatch))
		return
	}
	paths := make([]string, 0, n)
	for i := uint(0); i < n; i++ {
		size := win.DragQueryFile(h, i, nil, 0)
		if size == 0 || size > 32767 {
			continue
		}
		buf := make([]uint16, size+1)
		if win.DragQueryFile(h, i, &buf[0], uint(len(buf))) != 0 {
			paths = append(paths, readWide(buf))
		}
	}
	a.upload(paths)
}
