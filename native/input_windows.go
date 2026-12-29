package main

import (
	"path"
	"slices"
	"strings"
	"unicode/utf16"

	"charm.land/cvt"
	"github.com/lxn/win"
)

func keyDown(k int) bool { return win.GetKeyState(int32(k)) < 0 }
func mods() cvt.KeyMod {
	var m cvt.KeyMod
	if keyDown(win.VK_CONTROL) {
		m |= cvt.ModCtrl
	}
	if keyDown(win.VK_SHIFT) {
		m |= cvt.ModShift
	}
	if keyDown(win.VK_MENU) {
		m |= cvt.ModAlt
	}
	return m
}
func (a *desktop) cycleTab(back bool) {
	if len(a.tabs) == 0 {
		return
	}
	pos := slices.Index(a.tabs, a.active) + 1
	if back {
		pos = (pos + len(a.tabs)) % (len(a.tabs) + 1)
	} else {
		pos = (pos + 1) % (len(a.tabs) + 1)
	}
	if pos == 0 {
		a.activate(nil)
	} else {
		a.activate(a.tabs[pos-1])
	}
}
func (a *desktop) focusCycle(key string, back bool) {
	if a.modal != nil && a.modal.kind == "errors" {
		if key == "lookup" {
			a.focus("notices")
		} else {
			a.focus("lookup")
		}
		return
	}
	list := []string{"quick", "query", "command", "filter", "path", "lookup", "name", "host", "port", "user", "key", "secret", "test-response", "dir", "filename", "minutes"}
	idx := slices.Index(list, key)
	for range len(list) {
		if back {
			idx = (idx + len(list) - 1) % len(list)
		} else {
			idx = (idx + 1) % len(list)
		}
		if f := a.fields[list[idx]]; f != nil && f.shown {
			a.focus(list[idx])
			return
		}
	}
}
func (a *desktop) zoom(delta int) {
	if delta == 0 {
		a.prefs.Font = 15
	} else {
		a.prefs.Font = clamp(a.prefs.Font+delta, 11, 25)
	}
	a.prefsChanged()
}
func (a *desktop) key(k int, hwnd win.HWND) bool {
	return a.press(k, hwnd, mods())
}
func (a *desktop) press(k int, hwnd win.HWND, m cvt.KeyMod) bool {
	// Let the independent detail window handle its own keys, including
	// Escape and Alt+F4. They must not be sent to the SSH session.
	if p := a.panelForWindow(hwnd); p != nil && p.kind.details() {
		return false
	}
	if a.tabMenu.target != nil {
		a.dismissTabMenu()
		if k == win.VK_ESCAPE {
			return true
		}
	}
	ctrl, shift, alt := m&cvt.ModCtrl != 0, m&cvt.ModShift != 0, m&cvt.ModAlt != 0
	name := a.fieldKey(hwnd)
	if t := a.active; t.online() && a.remote != nil && (a.modal == nil || a.modal.kind == "document") {
		a.remote.Activity(t.id)
	}
	if alt && !ctrl && (k == win.VK_F4 || strings.ContainsRune("CSEVAFTNH", rune(k))) {
		return false
	}
	if f := a.fields[name]; f != nil && f.composing {
		return false
	}
	if name == "command" && a.modal == nil && !alt && (ctrl && k == 'V' || shift && k == win.VK_INSERT) {
		a.pasteCommand(hwnd)
		return true
	}
	if name != "" && ctrl && !alt && k == 'A' {
		win.SendMessage(hwnd, win.EM_SETSEL, 0, ^uintptr(0))
		return true
	}
	if a.modal != nil {
		if a.modal.kind == "document" {
			if k == win.VK_ESCAPE {
				a.dismissOrBack()
				return true
			}
			if k == 'S' && ctrl && !alt {
				a.saveDocument(a.modal)
				return true
			}
			return false
		}
		switch k {
		case win.VK_ESCAPE:
			a.dismissOrBack()
		case win.VK_RETURN:
			a.submitDialog(true)
		case win.VK_TAB:
			a.focusCycle(name, shift)
		case 'S':
			if ctrl && a.modal.kind == "edit" {
				a.submitDialog(false)
			} else {
				return false
			}
		default:
			return false
		}
		return true
	}
	t := a.active
	if a.floatMonitor != nil && hwnd == a.floatMonitor.hwnd {
		return false
	}
	if p := a.floatFiles; p != nil && hwnd == p.hwnd && (!a.fileFocus || p.tab != t || !t.online()) {
		return false
	}
	if t != nil && t.finding && !a.fileFocus && k == win.VK_F3 && !ctrl && !alt {
		if shift {
			a.find(-1)
		} else {
			a.find(1)
		}
		return true
	}
	if ctrl && !alt {
		switch {
		case k == 'K' && shift:
			a.favoriteMenu()
			return true
		case k == win.VK_TAB:
			a.cycleTab(shift)
			return true
		case k == 'N' && (shift || t == nil || name != ""):
			a.newConnection()
			return true
		case k == 'O' && (shift || t == nil || name != ""):
			a.manager()
			return true
		case k == 'W' && shift:
			a.closeTab(t, true)
			return true
		case k == 'L' && shift && t.online():
			a.focus("command")
			return true
		case k == 'F' && shift:
			a.toggleFind(true)
			return true
		case k == 'L' && a.fileFocus && t.online():
			a.editPath()
			return true
		case name != "" && k == 'L' && t.online():
			a.editPath()
			return true
		}
	}
	if name != "" {
		switch k {
		case win.VK_TAB:
			a.focusCycle(name, shift)
			return true
		case win.VK_ESCAPE:
			switch name {
			case "query":
				a.toggleFind(false)
			case "path":
				a.files.editingPath = false
				a.set("path", a.files.list.Path)
			case "command", "filter", "quick":
				a.set(name, "")
			}
			a.fileFocus = false
			a.focus("terminal")
			return true
		case win.VK_RETURN:
			switch name {
			case "quick":
				a.quickConnect()
			case "path":
				a.files.editingPath = false
				a.loadFiles(strings.TrimSpace(a.value("path")), "go")
				a.fileFocus = true
				a.focus("terminal")
			case "command":
				a.sendCommand()
			case "filter":
				if len(a.files.shown) > 0 {
					a.openFile(a.files.list.Entries[a.files.shown[0]])
				}
			case "query":
				if shift {
					a.find(-1)
				} else {
					a.find(1)
				}
			}
			return true
		case win.VK_UP, win.VK_DOWN:
			if name == "command" && t.online() && !ctrl && !alt && !shift {
				step := 1
				if k == win.VK_DOWN {
					step = -1
				}
				value := t.history.step(step, a.value(name))
				t.history.recalling = true
				a.set(name, value)
				t.history.recalling = false
				return true
			}
		}
		return false
	}
	if t == nil {
		if k == win.VK_TAB {
			a.focusCycle("", shift)
			return true
		}
		if k == win.VK_F1 {
			a.shortcuts()
			return true
		}
		return false
	}
	if a.fileFocus && t.online() {
		entry, ok := a.currentFile()
		switch k {
		case 'A':
			if !ctrl || shift || alt {
				return false
			}
			a.selectAllFiles()
		case win.VK_F5:
			a.reloadFiles()
		case win.VK_DELETE:
			if !ctrl && !shift && !alt {
				a.requestDeleteFile()
			}
		case win.VK_F3, win.VK_F4:
			if ok && !alt && !ctrl && !shift && entry.RegularFile(a.files.list.Path) && !a.files.loading {
				a.openDocument(entry, "", k == win.VK_F4, "")
			}
		case 'C':
			if !ctrl || alt {
				return false
			}
			if ok {
				if shift {
					a.copy(path.Join(a.files.list.Path, entry.Name))
				} else {
					a.copy(entry.Name)
				}
			}
		case win.VK_F2:
			if ok {
				a.fileName(entry.Name)
			}
		case win.VK_RETURN:
			if len(a.files.multi) > 1 {
				if !ctrl && !shift && !alt {
					a.downloadGroup()
				}
				return true
			}
			if ctrl && !shift && !alt {
				if ok && entry.SafeTarget(a.files.list.Path) {
					a.insertPath(path.Join(a.files.list.Path, entry.Name))
				} else if !ok {
					a.insertPath(a.files.list.Path)
				}
				return true
			}
			if ok {
				a.openFile(entry)
			}
		case win.VK_BACK:
			a.fileUp()
		case win.VK_ESCAPE:
			if len(a.files.multi) > 1 {
				a.files.clearPicked()
				a.invalidate()
				return true
			}
			a.fileFocus = false
		case win.VK_UP, win.VK_DOWN:
			f := &a.files
			if len(f.shown) == 0 {
				return true
			}
			idx := slices.IndexFunc(f.shown, func(i int) bool { return f.list.Entries[i].Name == f.selected })
			if f.cursor > 0 {
				idx = f.cursor - 1
			}
			if k == win.VK_DOWN {
				idx++
			} else {
				idx--
			}
			idx = clamp(idx, 0, len(f.shown)-1)
			a.selectFileRow(idx, ctrl && shift, shift)
			table := a.loc.table
			if a.floatFiles != nil {
				table = a.floatFiles.loc.table
			}
			rows := max(1, (table.h-28)/29)
			f.scroll = clamp(f.scroll, idx-rows+1, idx)
			a.invalidate()
		default:
			return false
		}
		return true
	}
	if k == win.VK_ESCAPE && t.selection && !t.finding {
		t.clearSelection()
		a.invalidate()
		return true
	}
	if k == win.VK_ESCAPE && t.finding {
		a.toggleFind(false)
		return true
	}
	if ctrl && !alt {
		switch {
		case k == 'C' && (t.selection || shift), k == win.VK_INSERT:
			a.terminalCopy()
			t.clearSelection()
			a.invalidate()
			return true
		case k == 'V':
			a.paste()
			return true
		case k == 0xbb || k == win.VK_ADD:
			a.zoom(1)
			return true
		case k == 0xbd || k == win.VK_SUBTRACT:
			a.zoom(-1)
			return true
		case k == '0':
			a.zoom(0)
			return true
		}
	}
	if k == win.VK_INSERT && shift {
		a.paste()
		return true
	}
	if t.term == nil {
		return true
	}
	if (k == win.VK_PRIOR || k == win.VK_NEXT) && shift {
		amount := max(1, t.term.Height()-1)
		if k == win.VK_NEXT {
			amount = -amount
		}
		t.term.SetScrollOffset(t.term.ScrollOffset() + amount)
		a.invalidate()
		return true
	}
	if !t.online() {
		return true
	}
	code := map[int]rune{
		win.VK_UP: cvt.KeyUp, win.VK_DOWN: cvt.KeyDown, win.VK_LEFT: cvt.KeyLeft, win.VK_RIGHT: cvt.KeyRight,
		win.VK_HOME: cvt.KeyHome, win.VK_END: cvt.KeyEnd, win.VK_INSERT: cvt.KeyInsert, win.VK_DELETE: cvt.KeyDelete,
		win.VK_PRIOR: cvt.KeyPgUp, win.VK_NEXT: cvt.KeyPgDown, win.VK_RETURN: cvt.KeyEnter, win.VK_ESCAPE: cvt.KeyEscape,
		win.VK_BACK: cvt.KeyBackspace, win.VK_TAB: cvt.KeyTab,
	}[k]
	if k >= win.VK_F1 && k <= win.VK_F12 {
		code = cvt.KeyF1 + rune(k-win.VK_F1)
	}
	if (ctrl || alt) && !(ctrl && alt) && k >= 'A' && k <= 'Z' {
		code = rune(k - 'A' + 'a')
	}
	if code != 0 {
		if !t.term.IsAltScreen() {
			submit := k == win.VK_RETURN || ctrl && (k == 'J' || k == 'M')
			if !submit {
				t.forgetPasteApproval()
			}
			switch {
			case submit:
				if !a.allowCommand(t, "", "发送回车") {
					return true
				}
				t.pending.Clear()
			case k == win.VK_BACK && !ctrl && !alt:
				t.pending.Backspace()
			default:
				// History, cursor motion and shell shortcuts can replace or
				// edit the line in ways that a local append cannot model.
				t.pending.Clear()
			}
		}
		t.clearSelection()
		t.term.SetScrollOffset(0)
		t.term.SendKey(cvt.KeyPressEvent{Code: code, Mod: m})
		a.schedule()
		return true
	}
	return false
}
func (a *desktop) character(u uint16) {
	if a.modal != nil || a.fileFocus || !a.active.online() {
		return
	}
	r := rune(u)
	if u >= 0xd800 && u < 0xdc00 {
		a.surrogate = u
		return
	}
	if u >= 0xdc00 && u < 0xe000 && a.surrogate != 0 {
		r = utf16.DecodeRune(rune(a.surrogate), r)
	}
	a.surrogate = 0
	t := a.active
	a.remote.Activity(t.id)
	if !t.term.IsAltScreen() {
		if (r == '\r' || r == '\n') && !a.allowCommand(t, "", "发送回车") {
			return
		}
		t.forgetPasteApproval()
		t.pending.Add(string(r))
	}
	t.clearSelection()
	t.term.SetScrollOffset(0)
	t.term.SendText(string(r))
	a.schedule()
}

// A dialog or tab can change while click messages from the previous frame
// are still queued. Discard the old callbacks before accepting more input.
func (a *desktop) resetPointer() {
	clear(a.areas)
	a.areas = a.areas[:0]
	a.down, a.hot, a.hoverCursor = "", "", 0
	if a.drag != "" {
		a.drag = ""
		a.stopSelectionScroll()
		win.ReleaseCapture()
	}
}

func (a *desktop) pointer(msg uint32, x, y int) {
	if len(a.areas) == 0 || a.renderingPanel != nil {
		return
	}
	a.mx, a.my = x, y
	onMenu := a.tabMenu.hit(x, y) != nil
	if !onMenu && (!a.tabMenu.anchor.in(x, y) || msg != win.WM_MOUSEMOVE) {
		a.dismissTabMenu()
	}
	z := a.hit(x, y)
	t := a.active
	inTerminal := !onMenu && a.modal == nil && t != nil && t.term != nil && a.loc.term.in(x, y) && y < a.loc.term.bottom()-44
	if t.online() && msg != win.WM_MOUSEMOVE && (inTerminal || a.loc.table.in(x, y)) {
		a.remote.Activity(t.id)
	}
	id := ""
	if z != nil {
		id = z.id
	}
	if msg == win.WM_MOUSEMOVE {
		if a.drag != "" {
			switch a.drag {
			case "panel-monitor", "panel-files":
				if abs(x-a.gripX)+abs(y-a.gripY) >= 6 {
					monitor := a.drag == "panel-monitor"
					a.drag, a.down = "", ""
					win.ReleaseCapture()
					a.floatPanel(monitor, true)
				}
			case "splitLeft":
				a.prefs.Left = clamp(x, 204, a.w*36/100)
				a.prefsChanged()
			case "splitBottom":
				a.prefs.Bottom = clamp(a.h-25-y, 165, (a.h-68)*51/100)
				a.prefsChanged()
			case "selection":
				if t != nil && t.term != nil {
					a.extendSelection(a.hitCell(x, y))
					a.selectionScroll(false)
				}
			case "scroll":
				a.moveScroll(y)
			case "mouse":
				if t.mouseOn() {
					pt := a.hitCell(x, y)
					t.term.SendMouse(cvt.MouseMotion{X: pt.X, Y: pt.Y, Button: cvt.MouseLeft, Mod: mods()})
				}
			}
			return
		}
		if id != a.hot {
			a.trackTab(z)
			a.hot = id
			a.schedule()
		}
		cursor := uintptr(32512)
		switch {
		case id == "drag-monitor" || id == "drag-files":
			cursor = 32646
		case id == "splitLeft":
			cursor = 32644
		case id == "splitBottom":
			cursor = 32645
		case z != nil && (z.click != nil || z.twice != nil):
			cursor = 32649
		case inTerminal:
			cursor = 32513
		}
		a.hoverCursor = systemCursor(cursor)
		win.SetCursor(a.hoverCursor)
		return
	}
	if msg == win.WM_MBUTTONUP {
		if inTerminal && z == nil && t.online() && !t.mouseOn() {
			a.pasteSelected()
			return
		}
		if strings.HasPrefix(id, "tab") {
			a.closeTab(a.tabByID(strings.TrimPrefix(id, "tab")), true)
		}
		return
	}
	if msg == win.WM_RBUTTONUP {
		if z != nil && z.menu != nil {
			z.menu()
			return
		}
		if inTerminal && z == nil {
			a.fileFocus = false
			if keyDown(win.VK_SHIFT) || keyDown(win.VK_CONTROL) || !t.online() {
				a.terminalMenu()
				return
			}
			if t.selection {
				a.pasteSelected()
				return
			}
			if t.mouseOn() {
				pt := a.hitCell(x, y)
				t.term.SendMouse(cvt.MouseClick{X: pt.X, Y: pt.Y, Button: cvt.MouseRight, Mod: mods()})
				t.term.SendMouse(cvt.MouseRelease{X: pt.X, Y: pt.Y, Button: cvt.MouseRight, Mod: mods()})
				return
			}
			a.paste()
		}
		return
	}
	if msg == win.WM_LBUTTONDBLCLK {
		a.down = ""
		if z != nil && z.twice != nil {
			z.twice()
			return
		}
		if z == nil && inTerminal {
			a.fileFocus = false
			win.SetFocus(a.hwnd)
			a.leftInTerminal(a.hitCell(x, y), true)
		}
		return
	}
	if msg == win.WM_LBUTTONUP {
		down, drag := a.down, a.drag
		a.down = ""
		a.drag = ""
		if drag != "" {
			a.stopSelectionScroll()
			win.ReleaseCapture()
			if (drag == "panel-monitor" || drag == "panel-files") && down == id && z != nil && z.click != nil {
				z.click()
			}
			if drag == "selection" && t != nil && t.term != nil {
				if t.selection && t.picked == "" {
					a.finishSelection(a.dragSelection.mode != "character")
				}
				a.invalidate()
			}
			if drag == "mouse" && t.mouseOn() {
				pt := a.hitCell(x, y)
				t.term.SendMouse(cvt.MouseRelease{X: pt.X, Y: pt.Y, Button: cvt.MouseLeft, Mod: mods()})
			}
			return
		}
		if z != nil && down == id && z.click != nil {
			z.click()
		}
		return
	}
	a.down = id
	if a.modal == nil {
		a.fileFocus = a.loc.table.in(x, y) || a.loc.tree.in(x, y)
		if a.loc.tree.in(x, y) && (a.files.selected != "" || len(a.files.multi) > 1) {
			a.files.clearPicked()
			a.invalidate()
		}
	}
	if id == "drag-monitor" || id == "detach-monitor" || id == "drag-files" || id == "detach-files" || id == "file-tab" || id == "task-tab" {
		a.gripX, a.gripY = x, y
		a.drag = "panel-files"
		if id == "drag-monitor" || id == "detach-monitor" {
			a.drag = "panel-monitor"
		}
		win.SetCapture(a.hwnd)
		return
	}
	if id == "splitLeft" || id == "splitBottom" {
		a.drag = id
		win.SetCapture(a.hwnd)
		return
	}
	if z != nil {
		if a.fileFocus {
			win.SetFocus(a.hwnd)
		}
		return
	}
	if a.modal != nil {
		return
	}
	win.SetFocus(a.hwnd)
	if !inTerminal {
		return
	}
	if a.loc.scroll.in(x, y) {
		a.drag = "scroll"
		a.moveScroll(y)
		win.SetCapture(a.hwnd)
		return
	}
	a.leftInTerminal(a.hitCell(x, y), false)
}
func (a *desktop) terminalMenu() {
	t := a.active
	if t == nil || t.term == nil {
		return
	}
	var copyAction, pasteAction, toCommand, pasteSelection func()
	if t.selection {
		copyAction = a.terminalCopy
		if t.online() {
			pasteSelection = a.pasteSelected
			toCommand = a.selectionToCommand
		}
	}
	if t.online() {
		pasteAction = a.paste
	}
	a.menu(menuAction("复制选区    Ctrl+Shift+C", copyAction), menuAction("粘贴选区    右键", pasteSelection), menuAction("将选区放入命令栏", toCommand), menuAction("粘贴剪贴板    Ctrl+V", pasteAction), menuItem{},
		menuAction("查找    Ctrl+Shift+F", func() { a.toggleFind(true) }),
		menuAction("清除滚动历史", a.clearScrollback))
}
func (a *desktop) moveScroll(y int) {
	if t := a.active; t != nil && t.term != nil {
		track := a.loc.scroll
		t.term.SetScrollOffset((track.bottom() - y) * t.term.ScrollbackLen() / max(1, track.h))
		a.schedule()
	}
}
func (a *desktop) wheel(x, y, delta int) {
	overMenu := a.tabMenu.hit(x, y) != nil
	a.dismissTabMenu()
	if overMenu {
		return
	}
	a.handleWheel(a.loc, x, y, delta, &a.wheelDelta, true)
}
func (a *desktop) handleWheel(loc layout, x, y, delta int, remainder *int, main bool) {
	*remainder += delta
	steps := *remainder / 120
	*remainder %= 120
	if steps == 0 {
		return
	}
	if d := a.modal; d != nil {
		if d.kind == "manager" && loc.groupList.in(x, y) {
			d.groupTop = max(0, d.groupTop-steps*3)
			a.invalidate()
		} else if d.kind == "manager" || d.kind == "open-tab" || d.kind == "group-edit" {
			d.top = max(0, d.top-steps*3)
			a.invalidate()
		}
		return
	}
	f, t := &a.files, a.active
	switch {
	case loc.left.in(x, y):
		a.monitorScroll = max(0, a.monitorScroll-steps*42)
	case loc.table.in(x, y):
		f.scroll = max(0, f.scroll-3*steps)
	case loc.tree.in(x, y):
		f.treeScroll = max(0, f.treeScroll-3*steps)
	case loc.transfers.in(x, y):
		f.tasksScroll = max(0, f.tasksScroll-2*steps)
	case main && y < 43 && len(a.tabs) > 0:
		a.cycleTab(steps > 0)
	case loc.term.in(x, y) && y < loc.term.bottom()-44 && t != nil && t.term != nil:
		switch {
		case keyDown(win.VK_CONTROL):
			a.zoom(steps)
		case t.online() && (t.term.IsAltScreen() || t.mouseOn()) && !keyDown(win.VK_SHIFT):
			btn := cvt.MouseWheelUp
			if steps < 0 {
				btn = cvt.MouseWheelDown
			}
			pt := a.hitCell(x, y)
			a.remote.Activity(t.id)
			for range min(8, abs(steps)) {
				t.term.SendMouse(cvt.MouseWheel{X: pt.X, Y: pt.Y, Button: btn, Mod: mods()})
			}
		default:
			t.term.SetScrollOffset(t.term.ScrollOffset() + steps*3)
		}
	}
	a.invalidate()
}
