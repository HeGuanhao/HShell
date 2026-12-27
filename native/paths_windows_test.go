package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/guard"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/lxn/win"
)

func TestPathDraft(t *testing.T) {
	draft, err := pathDraft("cat ", "/tmp/用户's file;$(rm -rf /)")
	if err != nil || draft != "cat '/tmp/用户'\"'\"'s file;$(rm -rf /)'" || guard.Check(draft) != "" {
		t.Fatalf("unsafe quoting %q %v", draft, err)
	}
	if v, err := pathDraft("rm -rf", "/etc"); err != nil || guard.Check(v) == "" {
		t.Fatal("path insert bypassed confirmation")
	}
	for _, p := range []string{"/tmp/../lost", "relative", "/tmp/name\nrm -rf /", "/tmp/\u202etxt", "/tmp/\x00end"} {
		if _, err = pathDraft("cat", p); err == nil {
			t.Fatal("unsafe path", p)
		}
	}
	for _, s := range []string{"cat '", "cat \"abc", "cat \\", "echo $(pwd"} {
		if _, err = pathDraft(s, "/tmp/$example"); err == nil {
			t.Fatal("unsafe draft", s)
		}
	}
}

func TestDirectoryBookmarks(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	dir := z.files.list.Path
	z.set("command", "cat")
	z.click("entry-readme.txt", false)
	z.press(win.VK_RETURN, z.hwnd, cvt.ModCtrl)
	if z.value("command") != "cat '"+dir+"/readme.txt'" || len(tab.history.lines) != 0 {
		t.Fatal("didn't fill safely", z.value("command"))
	}
	select {
	case <-srv.Inputs:
		t.Fatal("file action sent input")
	case <-time.After(40 * time.Millisecond):
	}
	z.directories()[0].do()
	l, err := z.readLibrary()
	if err != nil || len(l.Paths) != 1 || l.Paths[0].Path != dir || !l.Paths[0].belongs(tab) {
		t.Fatal("missing bookmark", err)
	}
	other := &sessionTab{p: tab.p}
	other.p.User = "another"
	if l.Paths[0].belongs(other) {
		t.Fatal("bookmark appeared after editing account")
	}
	other.p = tab.p
	other.p.ID = "other"
	if l.Paths[0].belongs(other) {
		t.Fatal("bookmark shared between profiles")
	}
	raw, err := os.ReadFile(z.libraryPath())
	if err != nil || bytes.Contains(raw, []byte(dir)) {
		t.Fatal("plain path on disk")
	}
	shortcut := z.directories()[0]
	z.loadFiles("/var/log", "go")
	z.wait("path", func() bool { return z.files.list.Path == "/var/log" })
	shortcut.do()
	if !strings.Contains(z.notice, "变化") {
		t.Fatal("stale action")
	}
	items := z.directories()
	if len(items) < 4 || len(items[1].sub) != 1 || items[1].sub[0].title != dir {
		t.Fatal("missing recent location")
	}
	items[len(items)-1].do()
	z.wait("jump to bookmark", func() bool { return z.files.list.Path == dir })
	z.directories()[0].do()
	if l, err = z.readLibrary(); err != nil || len(l.Paths) != 0 {
		t.Fatal("bookmark removal", err)
	}
	z.closeTab(tab, false)
	if tab.recentDirs != nil {
		t.Fatal("tab history not cleared")
	}
}

func TestWorkspaceAdditiveUpgrade(t *testing.T) {
	root := t.TempDir()
	a := &desktop{root: root}
	if err := profiles.WriteConfig(filepath.Join(root, "workspace.json"), map[string]any{"Version": 1, "Commands": []favorite{{Name: "old", Body: "pwd"}}}); err != nil {
		t.Fatal(err)
	}
	l, err := a.readLibrary()
	if err != nil || len(l.Paths) != 0 || len(l.Commands) != 1 || l.Commands[0].Body != "pwd" {
		t.Fatal("legacy library", l, err)
	}
}
