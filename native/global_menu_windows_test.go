package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

// Query the installed Win32 menus, rather than just the command table.
func TestGlobalTimeoutLabels(t *testing.T) {
	z := newStudio(t)
	check := func(want string) {
		t.Helper()
		count := 0
		for i, g := range groups {
			for k, item := range g.items {
				if item.id != cmdGlobalTimeout && item.id != cmdIdle {
					continue
				}
				count++
				menu := win.GetSubMenu(z.menuHandle, int32(i))
				var b [128]uint16
				m := win.MENUITEMINFO{FMask: win.MIIM_STRING, DwTypeData: &b[0], Cch: uint32(len(b))}
				m.CbSize = uint32(unsafe.Sizeof(m))
				if !win.GetMenuItemInfo(menu, uint32(k), 1, &m) || !strings.HasPrefix(readWide(b[:]), "全局会话超时 · "+want) {
					t.Fatal(g.title, readWide(b[:]), want)
				}
				if item.id == cmdIdle && win.GetSubMenu(menu, int32(k)) == 0 {
					t.Fatal("lost submenu")
				}
			}
		}
		if count != 2 {
			t.Fatal("expected global and session menu entries", count)
		}
	}
	check("30 分钟")
	z.command(cmdGlobalTimeout)
	z.render()
	z.set("minutes", "42")
	z.click("apply", false)
	check("42 分钟")
	z.command(cmdIdleBase + len(idleMinutes) - 1)
	check("永不自动断开")
}

func TestFolderPanel(t *testing.T) {
	z := newStudio(t)
	_, _ = z.launch()
	root := filepath.Join(t.TempDir(), "资料夹")
	if err := os.MkdirAll(filepath.Join(root, "空"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "read-me.txt"), []byte("integrity"), 0600); err != nil {
		t.Fatal(err)
	}
	if !z.canRun(cmdUploadFolder) {
		t.Fatal("folder upload missing")
	}
	z.pickFolder(true, remote.Entry{}, func(string) string { return "" })
	if len(z.transfers) > 0 {
		t.Fatal("cancel queued an upload")
	}
	z.pickFolder(true, remote.Entry{}, func(string) string { return root })
	z.wait("folder upload", func() bool { return len(z.transfers) == 1 && z.pendingCount() == 0 })
	if j := z.transfers[0]; j.State != "done" || !j.Folder {
		t.Fatal(j)
	}
	z.reloadFiles()
	z.wait("file refresh", func() bool { return !z.files.loading && !z.files.filtering })
	z.click("entry-资料夹", false)
	e, ok := z.currentFile()
	if !ok || !z.canRun(cmdDownload) || !z.canRun(cmdArchive) || e.Kind != "dir" {
		t.Fatal("folder actions", e)
	}
	var upload, download bool
	for _, a := range z.fileActions(e) {
		upload = upload || a.title == "上传文件夹…"
		download = download || a.title == "下载文件夹…"
	}
	if !upload || !download {
		t.Fatal("missing context actions")
	}
	dir := t.TempDir()
	z.pickFolder(false, e, func(string) string { z.files.clearPicked(); return dir })
	if z.lastCode != diag.Stale || len(z.transfers) != 1 {
		t.Fatal("stale pick")
	}
	z.click("entry-资料夹", false)
	z.pickFolder(false, e, func(string) string { return dir })
	z.wait("folder download", func() bool { return len(z.transfers) == 2 && z.pendingCount() == 0 })
	if j := z.transfers[0]; j.State != "done" || !j.Folder {
		t.Fatal(j)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "资料夹", "read-me.txt")); err != nil || string(data) != "integrity" {
		t.Fatal("bad contents", err)
	}
	if err := os.Rename(root, filepath.Join(filepath.Dir(root), "拖放目录")); err != nil {
		t.Fatal(err)
	}
	z.upload([]string{filepath.Join(filepath.Dir(root), "拖放目录")})
	z.wait("dropped folder", func() bool { return len(z.transfers) == 3 && z.pendingCount() == 0 })
	if j := z.transfers[0]; j.State != "done" || !j.Folder {
		t.Fatal(j)
	}
}
