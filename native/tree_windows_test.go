package main

import (
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/testssh"
	"github.com/lxn/win"
)

func TestDeleteTreeConfirmation(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	srv.TreeMode.Store(testssh.TreeConfirm)
	z.click("entry-文档", false)
	z.command(cmdDeleteTree)
	if z.modal != nil || !tab.deleting {
		t.Fatal("ordinary directory should start directly")
	}
	z.wait("ordinary directory", func() bool { return !tab.deleting && !z.files.loading })
	if srv.TreeCommits.Load() != 1 {
		t.Fatal(z.notice)
	}
	srv.TreeCommits.Store(0)
	srv.TreeRequests.Store(0)
	if err := z.remote.Mkdir(tab.id, "/", "projects"); err != nil {
		t.Fatal(err)
	}
	z.loadFiles("/", "go")
	z.wait("root directory", func() bool { return z.files.list.Path == "/" && !z.files.loading })
	z.files.selected = "projects"
	if !z.canRun(cmdDeleteTree) {
		t.Fatal("folder action unavailable")
	}
	z.command(cmdDeleteTree)
	z.render()
	d := z.modal
	if d == nil || !d.treeDelete || !strings.Contains(z.value("notices"), "/projects") || !strings.Contains(z.value("notices"), login(tab.p)) {
		t.Fatal("missing destination")
	}
	z.snap("delete-tree")
	z.set("filename", "projects ")
	z.applyDeleteFile(d)
	if z.modal != d || d.busy || srv.TreeRequests.Load() != 0 {
		t.Fatal("wrong name accepted")
	}
	z.set("filename", "projects")
	z.press(win.VK_RETURN, z.fieldsHandle("filename"), 0)
	if z.modal != d || d.busy || srv.TreeRequests.Load() != 0 {
		t.Fatal("Enter deleted a folder")
	}
	z.dismissOrBack()
	z.command(cmdDeleteTree)
	z.render()
	z.set("filename", "projects")
	z.files.selected = "report.csv"
	z.click("confirm-delete", false)
	if z.modal != nil || srv.TreeRequests.Load() != 0 || !strings.Contains(z.notice, "变化") {
		t.Fatal("stale row")
	}
	z.files.selected = "projects"
	z.command(cmdDeleteTree)
	z.render()
	z.set("filename", "projects")
	z.click("confirm-delete", false)
	if z.modal != nil || !tab.deleting || z.canRun(cmdDeleteTree) {
		t.Fatal("duplicate removal not blocked")
	}
	z.wait("server-side delete", func() bool { return !tab.deleting && !z.files.loading })
	if srv.TreeCommits.Load() != 1 || !strings.Contains(z.notice, "已删除整个") {
		t.Fatal(z.notice, srv.TreeRequests.Load())
	}
}
