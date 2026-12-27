package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"golang.org/x/sys/windows"
)

type favorite struct{ Name, Body string }
type workspace struct {
	Name           string
	Profiles       []string
	Active, Layout int
}
type library struct {
	Version  int
	Commands []favorite
	Spaces   []workspace
	Paths    []location
}

// Only explicit favorites, directory bookmarks and workspaces are persisted. No terminal text,
// input history, monitoring, authentication responses or draft commands.
func (a *desktop) libraryPath() string { return filepath.Join(a.root, "workspace.json") }
func (a *desktop) readLibrary() (library, error) {
	var l library
	legacy, err := profiles.ReadConfig(a.libraryPath(), &l)
	if errors.Is(err, os.ErrNotExist) {
		return library{Version: 1}, nil
	}
	if err != nil {
		return l, err
	}
	if legacy || l.Version != 1 || len(l.Commands) > 128 || len(l.Spaces) > 32 || len(l.Paths) > 256 {
		return l, diag.New(diag.Workspace, "工作区格式无效，已保留原文件")
	}
	return l, nil
}

func menuName(s string) string { return strings.ReplaceAll(s, "&", "&&") }
func validLabel(s string) bool {
	return s != "" && len([]rune(s)) <= 60 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (a *desktop) favoriteMenu() {
	l, err := a.readLibrary()
	if err != nil {
		a.warn(err)
		return
	}
	items := []menuItem{menuAction("新建快捷命令…", func() { a.editFavorite(favorite{}) })}
	if a.active.online() && a.value("command") != "" {
		items = append(items, menuAction("收藏命令栏内容…", func() { a.editFavorite(favorite{Body: a.value("command")}) }))
	}
	if len(l.Commands) > 0 {
		items = append(items, menuItem{})
	}
	var edit, remove []menuItem
	for i, c := range l.Commands {
		name := menuName(c.Name)
		action := menuItem{title: name}
		if a.active.online() {
			action.do = func() { a.useFavorite(c) }
		}
		items = append(items, action)
		edit = append(edit, menuAction(name, func() { a.editFavorite(c) }))
		remove = append(remove, menuAction(name, func() {
			if a.confirm("删除快捷命令", "确定删除「"+c.Name+"」？") {
				l.Commands = slices.Delete(l.Commands, i, i+1)
				a.warn(profiles.WriteConfig(a.libraryPath(), l))
			}
		}))
	}
	if len(edit) > 0 {
		items = append(items, menuItem{}, submenu("编辑快捷命令", edit...), submenu("删除快捷命令", remove...))
	}
	a.menu(items...)
}
func (a *desktop) editFavorite(c favorite) {
	a.display(&popup{kind: "favorite", title: "快捷命令 · 收藏与模板", icon: "Terminal", old: c.Name, dir: c.Body}, "name")
}

func (a *desktop) useFavorite(c favorite) {
	if !a.active.online() {
		a.problem(diag.Disconnected, "请先连接终端")
		return
	}
	if strings.Contains(c.Body, "{{input}}") {
		a.display(&popup{kind: "argument", title: "填写参数 · " + c.Name, icon: "Terminal", tab: a.active, dir: c.Body}, "filename")
		return
	}
	a.warn(a.fillCommand(a.active, c.Body, ""))
}

func (a *desktop) fillCommand(t *sessionTab, body, input string) error {
	if t != a.active || !t.online() {
		return diag.New(diag.Disconnected, "原会话已切换或断开")
	}
	v := strings.NewReplacer("{{host}}", t.p.Host, "{{user}}", t.p.User, "{{port}}", strconv.Itoa(t.p.Port), "{{dir}}", t.path, "{{input}}", input).Replace(body)
	if v == "" || strings.IndexFunc(v, unicode.IsControl) >= 0 || len(utf16.Encode([]rune(v))) > 65536 {
		return diag.New(diag.Input, "仅可填入单行命令，请检查参数或命令长度")
	}
	if a.fields["command"] == nil {
		return diag.New(diag.Terminal, "命令栏尚未就绪")
	}
	if draft := a.value("command"); draft != "" && draft != v && !a.confirm("替换草稿", "命令栏已有内容，确定替换？") {
		return nil
	}
	if t != a.active || !t.online() {
		return diag.New(diag.Disconnected, "原会话已切换或断开")
	}
	a.dismiss()
	a.set("command", v)
	a.focusNext = "command"
	a.invalidate()
	return nil
}

func (a *desktop) workspaceMenu() {
	l, err := a.readLibrary()
	if err != nil {
		a.warn(err)
		return
	}
	save := menuItem{title: "保存当前工作区…"}
	if len(a.tabs) > 0 {
		save.do = func() {
			a.display(&popup{kind: "workspace", title: "保存多会话工作区", icon: "Layers3"}, "name")
		}
	}
	items := []menuItem{save}
	if len(l.Spaces) > 0 {
		items = append(items, menuItem{})
	}
	var remove []menuItem
	for i, w := range l.Spaces {
		items = append(items, menuAction(fmt.Sprintf("恢复 %s · %d 个会话", menuName(w.Name), len(w.Profiles)), func() {
			if a.confirm("恢复工作区", fmt.Sprintf("将在当前窗口追加「%s」的 %d 个会话，未保存的密码需单独输入。不会重放历史命令。", w.Name, len(w.Profiles))) {
				a.restoreWorkspace(w)
			}
		}))
		remove = append(remove, menuAction(menuName(w.Name), func() {
			if a.confirm("删除工作区", "仅删除工作区「"+w.Name+"」，连接记录将保留。") {
				l.Spaces = slices.Delete(l.Spaces, i, i+1)
				a.warn(profiles.WriteConfig(a.libraryPath(), l))
			}
		}))
	}
	if len(remove) > 0 {
		items = append(items, menuItem{}, submenu("删除工作区", remove...))
	}
	a.menu(items...)
}

func (a *desktop) captureWorkspace(name string) (workspace, error) {
	w := workspace{Name: name, Layout: a.layout}
	for _, t := range a.tabs {
		p, ok := a.savedProfile(t)
		if !ok {
			return w, diag.New(diag.Missing, "部分标签已无连接记录，请先关闭这些标签")
		}
		if t == a.active {
			w.Active = len(w.Profiles)
		}
		w.Profiles = append(w.Profiles, p.ID)
	}
	if len(w.Profiles) == 0 || len(w.Profiles) > 100 {
		return w, diag.New(diag.Workspace, "每个工作区支持 1 至 100 个会话")
	}
	return w, nil
}
func (a *desktop) restoreWorkspace(w workspace) {
	if len(w.Profiles) == 0 || len(w.Profiles) > 100 {
		a.problem(diag.Workspace, "工作区记录无效")
		return
	}
	byID := make(map[string]profiles.Profile)
	for _, p := range a.book.List() {
		byID[p.ID] = p
	}
	var focus *sessionTab
	skipped := 0
	for i, id := range w.Profiles {
		p, ok := byID[id]
		if !ok {
			skipped++
			continue
		}
		if p.Auth == "password" && !p.Remembered {
			t := &sessionTab{id: rand.Text(), p: p, state: "closed", msg: "等待输入登录密码", prompt: &p}
			a.tabs = append(a.tabs, t)
		} else {
			a.connect(p, "", nil)
		}
		if i == w.Active || focus == nil {
			focus = a.tabs[len(a.tabs)-1]
		}
	}
	if focus != nil {
		a.balanceHistory()
		a.activate(focus)
		a.setLayout(w.Layout)
	}
	if skipped > 0 {
		a.problem(diag.Missing, fmt.Sprintf("已跳过 %d 个找不到连接记录的会话", skipped))
	}
	a.nextChallenge()
}

func (a *desktop) saveLibraryDialog(d *popup) error {
	l, err := a.readLibrary()
	if err != nil {
		return err
	}
	name := strings.TrimSpace(a.value("name"))
	if !validLabel(name) {
		return diag.New(diag.Workspace, "请填写 1 至 60 个字符的名称")
	}
	if d.kind == "favorite" {
		body := a.value("filename")
		if strings.TrimSpace(body) == "" || strings.IndexFunc(body, unicode.IsControl) >= 0 {
			return diag.New(diag.Input, "请填写单行命令，不可含换行或控制字符")
		}
		idx := -1
		for i, v := range l.Commands {
			if v.Name == d.old {
				idx = i
			} else if strings.EqualFold(v.Name, name) {
				return diag.New(diag.Workspace, "命令名称已存在")
			}
		}
		if idx >= 0 {
			l.Commands[idx] = favorite{name, body}
		} else {
			if len(l.Commands) >= 128 {
				return diag.New(diag.Workspace, "最多收藏 128 条命令")
			}
			l.Commands = append(l.Commands, favorite{name, body})
		}
	} else {
		w, err := a.captureWorkspace(name)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(l.Spaces, func(x workspace) bool { return strings.EqualFold(x.Name, name) })
		if i >= 0 {
			if !a.confirm("替换工作区", "工作区已存在，确认更新会话列表？") {
				return nil
			}
			l.Spaces[i] = w
		} else {
			if len(l.Spaces) >= 32 {
				return diag.New(diag.Workspace, "最多保存 32 个工作区")
			}
			l.Spaces = append(l.Spaces, w)
		}
	}
	if err = profiles.WriteConfig(a.libraryPath(), l); err != nil {
		return err
	}
	a.dismiss()
	a.toast("已加密保存到本机", false)
	return nil
}

func (a *desktop) importOpenSSH() {
	paths := a.chooseFiles("导入 OpenSSH 配置", "", false, false)
	if len(paths) != 1 {
		return
	}
	file, err := os.Open(paths[0])
	if err != nil {
		a.warn(err)
		return
	}
	plan, err := profiles.ParseOpenSSH(file, os.Getenv("USERNAME"))
	file.Close()
	if err != nil {
		a.warn(err)
		return
	}
	if !a.confirm("导入 OpenSSH", fmt.Sprintf("新增 %d 条连接，跳过 %d 项。仅导入地址、用户、端口和对应的跳板别名。\n\n不读取密钥，不执行命令，不自动连接。请在连接管理中检查认证方式。", len(plan.Profiles), plan.Skipped)) {
		return
	}
	if err = a.book.Import(plan); err != nil {
		a.warn(err)
		return
	}
	a.manager()
}
func (a *desktop) exportOpenSSH() {
	text, err := profiles.ExportOpenSSH(a.book.List())
	if err != nil {
		a.warn(err)
		return
	}
	if text == "" {
		a.problem(diag.Missing, "暂无可导出的连接记录")
		return
	}
	if !a.confirm("导出 OpenSSH", "导出文件包含明文主机地址、用户名、端口和跳板别名，不包含密码、密钥、私钥路径或指纹。请妥善保管。") {
		return
	}
	paths := a.chooseFiles("导出为新的 OpenSSH 配置文件", "hshell.conf", true, false)
	if len(paths) != 1 {
		return
	}
	if err = saveExport(paths[0], text); err != nil {
		a.warn(err)
		return
	}
	a.toast("已导出 OpenSSH 配置", false)
}

func saveExport(dest, text string) error {
	f, err := os.CreateTemp(filepath.Dir(dest), ".hshell-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(text); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	// Publish only as a new file, never replace an existing config or key.
	src, err := windows.UTF16PtrFromString(f.Name())
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(dest)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(src, dst, windows.MOVEFILE_WRITE_THROUGH)
}
