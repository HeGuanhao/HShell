package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

func TestBatchWindowsNames(t *testing.T) {
	dest := t.TempDir()
	left := remote.Entry{Name: "a.txt", Kind: "file"}
	for _, e := range []remote.Entry{
		{Name: "A.txt", Kind: "file"}, {Name: "NUL.txt", Kind: "file"}, {Name: "test:stream", Kind: "file"},
		{Name: "lost.", Kind: "file"}, {Name: "..", Kind: "file"}, {Name: "../escape", Kind: "file"},
		{Name: "dir", Kind: "dir"}, {Name: "link", Kind: "link"}, {Name: "\u202ebad", Kind: "file"},
	} {
		if checkBatchNames("/home/demo", dest, []remote.Entry{left, e}) == nil {
			t.Fatalf("accepted %q", e.Name)
		}
	}
	entries := []remote.Entry{left, {Name: "演示 1.txt", Kind: "file"}}
	if err := checkBatchNames("/home/demo", dest, entries); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "A.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkBatchNames("/home/demo", dest, entries); diag.Of(err, "") != diag.Exists {
		t.Fatal(err)
	}
}

func TestBatchFolderPicker(t *testing.T) {
	newStudio(t)
	if hr := win.OleInitialize(); int32(hr) < 0 {
		t.Fatal(pickerError(uint32(hr)))
	}
	defer win.OleUninitialize()
	d, err := newFolderDialog("选择保存文件夹")
	if err != nil {
		t.Fatal(err)
	}
	defer d.release()
	var flags uint32
	hr, _, _ := syscall.SyscallN(d.v.getOptions, uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(&flags)))
	if int32(hr) < 0 || flags&0x02000868 != 0x02000868 {
		t.Fatalf("options %x, hr=%x", flags, hr)
	}
}

func TestBatchDownload(t *testing.T) {
	z := newStudio(t)
	_, _ = z.launch()
	z.click("entry-readme.txt", false)
	z.selectFileRow(3, true, false)
	if len(z.files.multi) != 2 {
		t.Fatal(z.files.multi)
	}
	z.selectFileRow(3, true, false)
	if z.files.selected != "readme.txt" || z.files.multi != nil {
		t.Fatal("toggle")
	}
	z.selectFileRow(3, false, true)
	if len(z.files.multi) != 3 || !z.canRun(cmdDownload) {
		t.Fatal(z.files.multi)
	}
	for _, id := range []int{cmdDeleteFile, cmdDeleteTree, cmdFileMode, cmdArchive, cmdRenameFile, cmdPreviewFile, cmdEditFile} {
		if z.canRun(id) {
			t.Fatal("single action exposed", id)
		}
	}
	for _, k := range []int{win.VK_DELETE, win.VK_F2, win.VK_F3, win.VK_F4} {
		z.press(k, z.hwnd, 0)
		if z.modal != nil {
			t.Fatal("single shortcut", k)
		}
	}
	items := z.fileActions(remote.Entry{})
	if len(items) != 2 || !strings.Contains(items[0].title, "3 个文件") {
		t.Fatal(items)
	}
	z.press(win.VK_ESCAPE, z.hwnd, 0)
	items[0].do()
	if z.files.multi != nil || z.lastCode != diag.Stale {
		t.Fatal("stale group action", z.lastCode)
	}
	z.press('A', z.hwnd, cvt.ModCtrl)
	if len(z.files.multi) != 3 || z.files.multi[0] {
		t.Fatal("directory included", z.files.multi)
	}
	z.planDownloads(func(string) string { return "" })
	if len(z.transfers) != 0 || len(z.files.multi) != 3 {
		t.Fatal("picker cancellation")
	}
	dest := t.TempDir()
	z.lastCode = ""
	z.planDownloads(func(string) string { z.sortFiles(0, true); return dest })
	if len(z.transfers) != 0 || z.lastCode != diag.Stale {
		t.Fatal("stale picker", z.lastCode)
	}
	z.press('A', z.hwnd, cvt.ModCtrl)
	z.notice = ""
	z.snap("batch-download")
	z.planDownloads(func(title string) string {
		if !strings.Contains(title, "3 个文件") {
			t.Fatal(title)
		}
		return dest
	})
	z.wait("3 downloads", func() bool { return len(z.transfers) == 3 && z.pendingCount() == 0 })
	for _, j := range z.transfers {
		if j.State != "done" || j.Direction != "download" {
			t.Fatal(j)
		}
	}
	for _, name := range []string{"readme.txt", "report.csv", "配置示例.yaml"} {
		b, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil || string(b) != "HShell 测试文件\r\n" {
			t.Fatal(name, err, string(b))
		}
	}
	z.planDownloads(func(string) string { return dest })
	z.wait("existing file", func() bool { return z.lastCode == diag.Exists })
	if len(z.transfers) != 3 {
		t.Fatal("existing file queued")
	}
}

func TestBatchLimit(t *testing.T) {
	z := newStudio(t)
	f := &z.files
	f.list.Path = "/tmp"
	for i := 0; i <= remote.MaxFileBatch; i++ {
		f.list.Entries = append(f.list.Entries, remote.Entry{Name: fmt.Sprintf("demo-%04d", i), Kind: "file"})
		f.shown = append(f.shown, i)
	}
	z.selectFileRow(0, false, false)
	z.selectFileRow(remote.MaxFileBatch-1, false, true)
	if len(f.multi) != remote.MaxFileBatch {
		t.Fatal("max batch")
	}
	z.selectFileRow(remote.MaxFileBatch, true, false)
	if z.lastCode != diag.Limit || len(f.multi) != remote.MaxFileBatch || f.multi[remote.MaxFileBatch] {
		t.Fatal("over limit")
	}
	z.filterFiles()
	if len(f.multi) != 0 || f.selected != "" {
		t.Fatal("stale row")
	}
}
