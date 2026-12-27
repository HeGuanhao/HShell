package main

import (
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/lxn/win"
	"mvdan.cc/sh/v3/syntax"
)

type location struct {
	Profile, Login, Path string
}

func (b location) belongs(t *sessionTab) bool {
	return t != nil && t.p.ID != "" && b.Profile == t.p.ID && b.Login == login(t.p)
}
func usablePath(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p && len(p) <= 4096 && strings.IndexFunc(p, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) < 0
}
func (t *sessionTab) visited(p string) {
	if !usablePath(p) {
		return
	}
	t.recentDirs = slices.DeleteFunc(t.recentDirs, func(s string) bool { return s == p })
	if len(t.recentDirs) >= 12 {
		t.recentDirs = slices.Delete(t.recentDirs, 0, 1)
	}
	t.recentDirs = append(t.recentDirs, p)
}
func (a *desktop) toggleDirectory(t *sessionTab, p string) {
	if !t.online() || a.active != t || t.p.ID == "" || !usablePath(p) {
		a.problem(diag.Stale, "目录或会话无效，请重新选择")
		return
	}
	l, err := a.readLibrary()
	if err != nil {
		a.warn(err)
		return
	}
	item := location{t.p.ID, login(t.p), p}
	index := slices.Index(l.Paths, item)
	msg := "已收藏到当前连接的常用目录"
	if index >= 0 {
		l.Paths = slices.Delete(l.Paths, index, index+1)
		msg = "已取消收藏目录"
	} else {
		if len(l.Paths) >= 256 {
			a.problem(diag.Limit, "最多收藏 256 个目录，请先移除不再使用的目录")
			return
		}
		l.Paths = append(l.Paths, item)
	}
	if err = profiles.WriteConfig(a.libraryPath(), l); err != nil {
		a.warn(err)
		return
	}
	a.toast(msg, false)
}

func (a *desktop) directories() []menuItem {
	t := a.active
	dir := a.files.list.Path
	if !t.online() || dir == "" || a.files.loading {
		return nil
	}
	l, err := a.readLibrary()
	if err != nil {
		a.warn(err)
		return nil
	}
	valid := func() bool {
		if a.active != t || !t.online() || a.files.list.Path != dir || a.files.loading || a.modal != nil {
			a.problem(diag.Stale, "目录或会话已变化，请重新打开菜单")
			return false
		}
		return true
	}
	open := func(p string) menuItem {
		return menuItem{title: menuName(p), checked: p == dir, do: func() {
			if !valid() {
				return
			}
			a.files.tasks = false
			if a.prefs.Folded {
				a.foldFiles()
			}
			a.loadFiles(p, "go")
		}}
	}
	label := "收藏当前目录"
	var saved, remove, recent []menuItem
	for _, item := range l.Paths {
		if !item.belongs(t) || !usablePath(item.Path) {
			continue
		}
		if item.Path == dir {
			label = "取消收藏当前目录"
		}
		saved = append(saved, open(item.Path))
		remove = append(remove, menuAction(menuName(item.Path), func() {
			if valid() {
				a.toggleDirectory(t, item.Path)
			}
		}))
	}
	for _, p := range slices.Backward(t.recentDirs) {
		if p != dir {
			recent = append(recent, open(p))
		}
	}
	items := []menuItem{menuAction(label, func() {
		if valid() {
			a.toggleDirectory(t, dir)
		}
	})}
	if len(recent) > 0 {
		items = append(items, submenu("最近浏览 · 当前标签", recent...))
	}
	if len(saved) > 0 {
		items = append(items, submenu("移除收藏", remove...), menuItem{})
		items = append(items, saved...)
	}
	return items
}
func (a *desktop) directoryMenu() {
	if items := a.directories(); len(items) > 0 {
		a.menu(items...)
	}
}

// Append a single POSIX shell word to a complete draft. Remote names never
// enter the template engine, clipboard, history or terminal automatically.
func pathDraft(draft, p string) (string, error) {
	if !usablePath(p) {
		return "", diag.New(diag.FilePath, "路径过长或含有不可显示的字符，未填入命令栏")
	}
	if draft != "" {
		if len(draft) > 64<<10 || strings.HasSuffix(draft, "\\") || strings.ContainsAny(draft, "\r\n\x00") {
			return "", diag.New(diag.Input, "请先完成当前命令")
		}
		if _, err := syntax.NewParser().Parse(strings.NewReader(draft), ""); err != nil {
			return "", diag.New(diag.Input, "请先补全命令中的引号或语法")
		}
		if !strings.HasSuffix(draft, " ") {
			draft += " "
		}
	}
	result := draft + "'" + strings.ReplaceAll(p, "'", "'\"'\"'") + "'"
	if len(utf16.Encode([]rune(result))) > 65536 {
		return "", diag.New(diag.Input, "填入后命令过长")
	}
	return result, nil
}
func (a *desktop) insertPath(p string) {
	if !a.active.online() || a.modal != nil {
		return
	}
	if a.fields["command"] == nil {
		a.problem(diag.Terminal, "命令栏尚未就绪")
		return
	}
	v, err := pathDraft(a.value("command"), p)
	if err != nil {
		a.warn(err)
		return
	}
	a.fileFocus = false
	a.set("command", v)
	a.focus("command")
	win.SendMessage(a.fieldsHandle("command"), win.EM_SETSEL, uintptr(len(utf16.Encode([]rune(v)))), ^uintptr(0))
	a.invalidate()
}
