package main

import (
	"path"
	"strings"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/remote"
)

func (a *desktop) sortChoices() []menuItem {
	f := &a.files
	var items []menuItem
	for i, title := range fileColumns {
		items = append(items, menuItem{title: title, checked: f.sort == i, do: func() { a.sortFiles(i, f.desc) }})
	}
	return append(items, menuItem{},
		menuItem{title: "取消排序（服务器顺序）", checked: f.sort == serverOrder, do: func() { a.sortFiles(serverOrder, false) }},
		menuItem{title: "升序", checked: f.sort != serverOrder && !f.desc, do: func() { a.sortFiles(max(f.sort, 0), false) }},
		menuItem{title: "降序", checked: f.sort != serverOrder && f.desc, do: func() { a.sortFiles(max(f.sort, 0), true) }})
}

func (a *desktop) fileMenu(e remote.Entry) {
	if !a.active.online() || a.files.list.Path == "" || a.files.loading || a.modal != nil {
		return
	}
	a.menu(a.fileActions(e)...)
}

// File actions are bound to the original tab, canonical directory and row.
// A refresh while the native menu is open must not retarget an operation.
func (a *desktop) fileActions(e remote.Entry) []menuItem {
	if len(a.files.multi) > 1 {
		return a.groupActions()
	}
	t, dir := a.active, a.files.list.Path
	item := func(label string, fn func()) menuItem {
		return menuAction(label, func() {
			if t != a.active || !t.online() || a.files.list.Path != dir || a.files.loading || a.modal != nil {
				a.problem(diag.Stale, "会话或目录已变化，请重新选择")
				return
			}
			if e.Name != "" {
				if current, ok := a.currentFile(); !ok || current != e {
					a.problem(diag.Stale, "文件已变化，请重新选择")
					return
				}
			}
			fn()
		})
	}
	items := []menuItem{item("刷新\tF5", a.reloadFiles), submenu("排序方式", a.sortChoices()...), {}}
	if e.Kind == "dir" || e.Kind == "link" {
		items = append(items, item("打开目录\tEnter", func() { a.openFile(e) }))
	}
	if e.RegularFile(dir) {
		items = append(items, item("打开预览\tF3", func() { a.openDocument(e, "", false, "") }),
			submenu("打开方式",
				item("自动识别文本", func() { a.openDocument(e, "", false, "") }),
				item("UTF-8 文本", func() { a.openDocument(e, "UTF-8", false, "") }),
				item("GB18030 / GBK 文本", func() { a.openDocument(e, "GB18030", false, "") }),
				item("十六进制预览", func() { a.openDocument(e, "HEX", false, "") })),
			item("编辑文件…\tF4", func() { a.openDocument(e, "", true, "") }),
			submenu("选择文本编辑器",
				item("HShell 内置编辑器", func() { a.openDocument(e, "", true, "") }),
				item("Windows 记事本…", func() { a.openDocument(e, "", true, "notepad") }),
				item("其他本地编辑器…", func() { a.openDocument(e, "", true, "choose") })))
	}
	if e.Name != "" {
		items = append(items, item("复制路径\tCtrl+Shift+C", func() { a.copy(path.Join(dir, e.Name)) }),
			item("复制文件名\tCtrl+C", func() { a.copy(e.Name) }))
	} else {
		items = append(items, item("复制当前目录路径", func() { a.copy(dir) }))
	}
	if e.Name == "" || e.SafeTarget(dir) {
		items = append(items, item("将路径填入命令栏\tCtrl+Enter", func() { a.insertPath(path.Join(dir, e.Name)) }))
	}
	items = append(items, item("常用目录与最近浏览…", a.directoryMenu))
	items = append(items, menuItem{})
	if e.Kind == "file" || e.Kind == "link" {
		items = append(items, item("下载…", func() { a.download(e) }))
	}
	if e.Kind == "dir" && e.SafeTarget(dir) {
		items = append(items, item("下载文件夹…", func() { a.download(e) }))
	}
	items = append(items, item("上传到当前目录…", func() { a.upload(nil) }), item("上传文件夹…", a.uploadFolder))
	if e.SafeTarget(dir) {
		items = append(items, item("打包传输为 ZIP…", func() { a.archive(e) }))
	}
	items = append(items, menuItem{}, submenu("新建",
		item("空白文件…", a.newFile),
		item("文件夹…", func() { a.fileName("") })))
	if e.Name != "" {
		items = append(items, item("重命名…\tF2", func() { a.fileName(e.Name) }))
	}
	if e.SafeTarget(dir) {
		items = append(items, menuItem{}, item("文件权限…", func() { a.permissions(e) }))
	}
	if e.Name != "" {
		items = append(items, item("属性…", func() { a.fileProperties(e) }))
	}
	if e.SafeTarget(dir) && !t.deleting {
		title := "永久删除文件\tDel"
		if e.Kind == "dir" {
			title = "仅删除空目录\tDel"
		}
		items = append(items, menuItem{}, item(title, a.requestDeleteFile))
		if e.CanDeleteTree(dir) {
			items = append(items, menuItem{}, item("在服务器上永久删除整个目录（含内容）", a.requestDeleteTree))
		}
	}
	return items
}

func (a *desktop) moreFileActions() {
	e, _ := a.currentFile()
	a.fileMenu(e)
}

func (a *desktop) archive(e remote.Entry) {
	t, dir := a.active, a.files.list.Path
	if !t.online() || !e.SafeTarget(dir) {
		return
	}
	dest := a.chooseFiles("打包下载为 ZIP（跳过符号链接和特殊文件）", suggestedName(e.Name)+".zip", true, false)
	if len(dest) != 1 {
		return
	}
	if !strings.HasSuffix(strings.ToLower(dest[0]), ".zip") {
		a.problem(diag.Archive, "请指定以 .zip 结尾的文件名")
		return
	}
	if t != a.active || !t.online() {
		return
	}
	go func() {
		if err := a.remote.Archive(t.id, dir, e, dest[0]); err != nil {
			a.post(func() { a.warn(err) })
		}
	}()
}

func (a *desktop) newFile() {
	if !a.active.online() || a.files.list.Path == "" || a.files.loading {
		return
	}
	a.display(&popup{kind: "name", title: "新建文件", icon: "FileText", tab: a.active, dir: a.files.list.Path, newFile: true}, "filename")
}
