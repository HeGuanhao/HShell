package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

func TestFileMenuAndOrdering(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	z.click("entry-report.csv", false)
	e, _ := z.currentFile()
	items := z.fileActions(e)
	var actions []func()
	menu := createMenuTree(items, &actions)
	if menu == 0 {
		t.Fatal("popup creation failed")
	}
	defer win.DestroyMenu(menu)
	if int(win.GetMenuItemCount(menu)) != len(items) || len(actions) < 20 {
		t.Fatal("missing menu items", len(actions))
	}
	var groups []string
	var labels []string
	for i, item := range items {
		labels = append(labels, item.title)
		if len(item.sub) > 0 {
			sub := win.GetSubMenu(menu, int32(i))
			if sub == 0 || int(win.GetMenuItemCount(sub)) != len(item.sub) {
				t.Fatal("missing submenu", item.title)
			}
			groups = append(groups, item.title)
		}
	}
	for _, label := range []string{"排序方式", "打开方式", "选择文本编辑器", "新建"} {
		if !slices.Contains(groups, label) {
			t.Fatal(label)
		}
	}
	for _, label := range []string{"打包传输为 ZIP…", "文件权限…", "属性…"} {
		if !slices.Contains(labels, label) {
			t.Fatal(label)
		}
	}
	blank := z.fileActions(remote.Entry{})
	for _, item := range blank {
		if strings.Contains(item.title, "删除") || strings.Contains(item.title, "编辑") || strings.Contains(item.title, "属性") {
			t.Fatal("unsafe background action")
		}
	}
	z.press('C', z.hwnd, cvt.ModCtrl)
	if z.clipboard.s != e.Name {
		t.Fatal("file name copy failed")
	}
	z.press('C', z.hwnd, cvt.ModCtrl|cvt.ModShift)
	if z.clipboard.s != "/home/demo/report.csv" {
		t.Fatal("full path copy failed")
	}
	z.click("entry-readme.txt", false)
	for _, m := range items {
		if strings.HasPrefix(m.title, "永久删除") {
			m.do()
		}
	}
	if z.modal != nil || tab.deleting {
		t.Fatal("stale menu applied to another file")
	}
	z.files.list.Entries = []remote.Entry{
		{Name: "app-10.log", Kind: "file", Size: 5000, Modified: 300},
		{Name: "app-2.log", Kind: "file", Size: 60000, Modified: 100},
		{Name: "folder", Kind: "dir", Size: 8000, Modified: 20},
		{Name: "App-1.log", Kind: "file", Size: 2, Modified: 200},
	}
	z.files.selected = "app-2.log"
	z.filterFiles()
	expect := func(order ...string) {
		t.Helper()
		var names []string
		for _, i := range z.files.shown {
			names = append(names, z.files.list.Entries[i].Name)
		}
		if !slices.Equal(names, append([]string{"folder"}, order...)) {
			t.Fatal("unexpected sort", names, order)
		}
		if z.files.selected != "app-2.log" {
			t.Fatal("selection lost")
		}
	}
	expect("App-1.log", "app-2.log", "app-10.log")
	z.click("sort文件名", false)
	expect("app-10.log", "app-2.log", "App-1.log")
	z.click("sort大小", false)
	expect("App-1.log", "app-10.log", "app-2.log")
	z.click("sort大小", false)
	expect("app-2.log", "app-10.log", "App-1.log")
	z.click("sort修改时间", false)
	expect("app-2.log", "App-1.log", "app-10.log")
	choices := z.sortChoices()
	choices[len(choices)-1].do()
	expect("app-10.log", "App-1.log", "app-2.log")
	if tab.fileSort != 3 || !tab.fileDesc {
		t.Fatal("sort not retained per tab")
	}
	z.set("filter", "-2.")
	if len(z.files.shown) != 1 {
		t.Fatal("sort lost filter")
	}
	z.set("filter", "")
	expect("app-10.log", "App-1.log", "app-2.log")
	z.click("sort修改时间", false)
	if tab.fileSort != serverOrder || tab.fileDesc || !slices.Equal(z.files.shown, []int{0, 1, 2, 3}) || z.files.selected != "app-2.log" {
		t.Fatal("third click did not restore the original server order", z.files.shown)
	}
	z.click("sort文件名", false)
	expect("App-1.log", "app-2.log", "app-10.log")
	z.set("filter", "app")
	for _, opt := range z.sortChoices() {
		if strings.HasPrefix(opt.title, "取消排序") {
			opt.do()
		}
	}
	if !slices.Equal(z.files.shown, []int{0, 1, 3}) || tab.fileSort != serverOrder {
		t.Fatal("filter should survive resetting the sort", z.files.shown)
	}
}

func TestRemoteDocumentAndFileDialogs(t *testing.T) {
	z := newStudio(t)
	_, sess := z.launch()
	sess.p.Host = "192.0.2.18"
	sess.p.Port = 22
	z.click("entry-配置示例.yaml", false)
	z.command(cmdFileProperties)
	z.render()
	if !strings.Contains(z.value("notices"), "/home/demo/配置示例.yaml") {
		t.Fatal("missing path")
	}
	z.click("copy-properties", false)
	if !strings.Contains(z.clipboard.s, "权限") {
		t.Fatal("missing metadata")
	}
	z.click("close-properties", false)
	z.command(cmdFileMode)
	z.render()
	if z.value("mode") != "644" {
		t.Fatal("wrong permissions", z.value("mode"))
	}
	z.click("perm-0-2", false)
	if z.value("mode") != "744" {
		t.Fatal("checkbox mismatch", z.value("mode"))
	}
	z.set("mode", "600")
	if z.modal.perm != 0600 {
		t.Fatal("octal mismatch")
	}
	z.snap("full-permissions")
	z.set("mode", "987")
	z.applyPermissions(z.modal)
	if z.modal.busy {
		t.Fatal("invalid octal mode accepted")
	}
	z.press(win.VK_RETURN, z.fieldsHandle("mode"), 0)
	if z.modal == nil || z.modal.busy {
		t.Fatal("implicit permission change")
	}
	z.set("mode", "600")
	z.click("apply-permissions", false)
	z.wait("permission refresh", func() bool { return !z.files.loading && (z.modal == nil || !z.modal.busy) })
	if e, ok := z.currentFile(); !ok || e.Perm != 0600 || z.modal != nil {
		t.Fatal("file mode not updated", e, z.notice)
	}
	z.click("entry-配置示例.yaml", false)
	z.press(win.VK_F3, z.hwnd, 0)
	z.wait("preview", func() bool { return z.modal != nil && z.modal.doc != nil })
	z.render()
	if z.modal.editText || !strings.Contains(z.value("document"), "HShell") {
		t.Fatal("text preview missing")
	}
	z.click("document-action", false)
	if !z.modal.editText {
		t.Fatal("edit mode")
	}
	if z.press(win.VK_RETURN, z.fieldsHandle("document"), 0) {
		t.Fatal("Enter must insert a newline")
	}
	z.set("document", "server:\r\n  host: 127.0.0.1\r\n  port: 8080\r\n  name: 示例服务\r\n")
	if !z.unsavedDocument() {
		t.Fatal("undetected edits")
	}
	z.snap("full-document")
	if !z.press('S', z.fieldsHandle("document"), cvt.ModCtrl) {
		t.Fatal("save shortcut")
	}
	z.wait("saved", func() bool { return (z.modal == nil || !z.modal.busy) && !z.files.loading })
	if z.modal != nil || !strings.Contains(z.notice, "已保存到服务器") {
		t.Fatal("save failed", z.notice)
	}
	z.click("entry-配置示例.yaml", false)
	z.press(win.VK_F4, z.hwnd, 0)
	z.wait("editor", func() bool { return z.modal != nil && z.modal.doc != nil })
	z.render()
	if !z.modal.editText || !strings.Contains(z.value("document"), "示例服务") || z.unsavedDocument() {
		t.Fatal("saved text was not restored")
	}
	z.click("document-close", false)
	z.click("new-file", false)
	z.set("filename", "新文件.txt")
	z.click("apply", false)
	z.wait("new file", func() bool { return !z.files.loading && z.modal == nil })
	if e, ok := z.currentFile(); !ok || e.Name != "新文件.txt" || e.Size != 0 {
		t.Fatal("new file missing", e)
	}
	if !sess.online() {
		t.Fatal("file operations interrupted SSH")
	}
}

func TestFileMenuCleanup(t *testing.T) {
	z := newStudio(t)
	_, sess := z.launch()
	z.click("entry-readme.txt", false)
	e, _ := z.currentFile()
	exercise := func() {
		for range 10 {
			var actions []func()
			menu := createMenuTree(z.fileActions(e), &actions)
			if menu == 0 || !win.DestroyMenu(menu) {
				t.Fatal("menu handle leaked")
			}
		}
		z.openDocument(e, "", false, "")
		z.wait("preview cleanup", func() bool { return z.modal != nil && z.modal.doc != nil })
		z.render()
		z.dismissOrBack()
		z.render()
		if z.fields["document"] != nil || z.modal != nil || !sess.online() {
			t.Fatal("preview cleanup failed")
		}
	}
	exercise()
	runtime.GC()
	start := readFootprint()
	for range 30 {
		exercise()
	}
	runtime.GC()
	end := readFootprint()
	t.Logf("300 popup menus and 30 previews, start %s, end %s", start, end)
	if end.gdi > start.gdi+4 || end.objects > start.objects+4 || end.handles > start.handles+15 || end.goroutines > start.goroutines+8 || end.heap > start.heap+5 {
		t.Fatal("file menu resources increased unexpectedly")
	}
}

func TestLocalEditorCopyProtection(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "副本.txt")
	if err := writeNewCopy(file, []byte("keep")); err != nil {
		t.Fatal(err)
	}
	if err := writeNewCopy(file, []byte("overwrite")); err == nil {
		t.Fatal("existing file overwritten")
	}
	if b, _ := os.ReadFile(file); string(b) != "keep" {
		t.Fatal("local content lost")
	}
	z := newStudio(t)
	z.launch()
	z.click("entry-readme.txt", false)
	z.command(cmdEditFile)
	z.wait("editor", func() bool { return z.modal != nil && z.modal.doc != nil })
	z.render()
	z.modal.localCopy = file
	if err := z.reloadLocalCopy(z.modal); err != nil || z.value("document") != "keep" {
		t.Fatal("local reload", err)
	}
	if !z.unsavedDocument() {
		t.Fatal("external copy should remain unsaved")
	}
	remoteFile, err := z.remote.ReadDocument(z.active.id, z.files.list.Path, z.modal.entry, "")
	if err != nil || remoteFile.Text != z.modal.doc.Text {
		t.Fatal("external file was automatically pushed")
	}
	z.dismiss()
}

func TestPermissionParsing(t *testing.T) {
	for _, val := range []string{"777", "600", "400", "000", "755", "644"} {
		if _, ok := parsePermissions(val); !ok {
			t.Error(val)
		}
	}
	for _, val := range []string{"", "-1", "078", "7", "0777", "888", " 12"} {
		if _, ok := parsePermissions(val); ok {
			t.Error(val)
		}
	}
}
