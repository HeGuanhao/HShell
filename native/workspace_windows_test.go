package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

func TestTemplatesWorkspaceAndPanes(t *testing.T) {
	z := newStudio(t)
	server, first := z.launch()
	z.editFavorite(favorite{})
	z.render()
	z.set("name", "服务日志")
	z.set("filename", "journalctl -u {{input}} # {{user}}@{{host}}")
	z.snap("favorite")
	z.click("apply", false)
	l, err := z.readLibrary()
	if err != nil || len(l.Commands) != 1 {
		t.Fatal(err, l)
	}
	z.useFavorite(l.Commands[0])
	z.render()
	z.set("filename", "gateway")
	z.click("apply", false)
	z.render()
	if got := z.value("command"); got != "journalctl -u gateway # demo@127.0.0.1" {
		t.Fatal(got)
	}
	if err = z.fillCommand(first, "bad\ninput", ""); err == nil {
		t.Fatal("multiline command allowed")
	}
	select {
	case <-server.Inputs:
		t.Fatal("template executed")
	case <-time.After(40 * time.Millisecond):
	}
	for i := range 3 {
		z.connect(first.p, "", nil)
		z.active.p.Name = []string{"测试节点 · 02", "应用服务 · 03", "回环测试 · 04"}[i]
	}
	z.wait("four connections", func() bool {
		for _, tab := range z.tabs {
			if !tab.online() || !strings.Contains(tab.term.String(), "终端已就绪") {
				return false
			}
		}
		return true
	})
	z.command(cmdFourPane)
	z.render()
	z.resizeTerminal()
	z.snap("panes")
	if len(z.views) != 4 || z.active != z.tabs[3] {
		t.Fatal("four-pane selection")
	}
	for _, v := range z.views {
		if !z.visibleTab(v.tab) {
			t.Fatal("hidden view")
		}
	}
	z.click("pane-"+first.id, false)
	z.render()
	if z.active != first || z.value("command") != "journalctl -u gateway # demo@127.0.0.1" {
		t.Fatal("draft not restored")
	}
	z.command(cmdTwoPane)
	z.render()
	z.resizeTerminal()
	if len(z.views) != 2 || z.visibleTab(z.tabs[3]) {
		t.Fatal("off-page pane visible")
	}
	z.display(&popup{kind: "workspace", icon: "Layers3", title: "保存工作区"}, "name")
	z.render()
	z.set("name", "我的工作区")
	z.click("apply", false)
	z.render()
	l, err = z.readLibrary()
	if err != nil || len(l.Spaces) != 1 || len(l.Spaces[0].Profiles) != 4 || l.Spaces[0].Layout != 2 {
		t.Fatal(l, err)
	}
	raw, err := os.ReadFile(z.libraryPath())
	if err != nil || bytes.Contains(raw, []byte("journalctl")) || bytes.Contains(raw, []byte("gateway")) {
		t.Fatal("plaintext or replay state", err)
	}
	for len(z.tabs) > 0 {
		z.closeTab(z.tabs[len(z.tabs)-1], false)
	}
	z.restoreWorkspace(l.Spaces[0])
	z.wait("restored", func() bool {
		return len(z.tabs) == 4 && !slices.ContainsFunc(z.tabs, func(t *sessionTab) bool { return !t.online() })
	})
	z.render()
	if z.value("command") != "" || len(z.views) != 2 {
		t.Fatal("draft replayed or layout missing")
	}
	select {
	case <-server.Inputs:
		t.Fatal("workspace replayed input")
	case <-time.After(40 * time.Millisecond):
	}
	z.command(cmdOnePane)
	z.render()
	if len(z.views) != 0 {
		t.Fatal("stale pane")
	}
}

func TestDialogChallengeAndSafeExport(t *testing.T) {
	z := newStudio(t)
	server, tab := z.launch()
	server.Interactive.Store(true)
	p := tab.p
	p.Auth = "interactive"
	p.ID = ""
	p, err := z.book.Save(profiles.Draft{Profile: p})
	if err != nil {
		t.Fatal(err)
	}
	z.connect(p, "", nil)
	for _, v := range []string{server.Password, "008144"} {
		z.wait("interactive", func() bool { return z.modal != nil && z.modal.kind == "question" })
		z.render()
		if win.SendMessage(z.fieldsHandle("secret"), win.EM_GETPASSWORDCHAR, 0, 0) == 0 {
			t.Fatal("unmasked reply")
		}
		z.set("secret", v)
		z.click("apply", false)
	}
	z.wait("authenticated", func() bool { return z.active.online() })
	z.render()
	if z.fields["secret"] != nil {
		t.Fatal("prompt survived login")
	}
	text, err := profiles.ExportOpenSSH(z.book.List())
	if err != nil || strings.Contains(text, server.Password) {
		t.Fatal("unsafe export", err)
	}
	name := filepath.Join(t.TempDir(), "config")
	if err = saveExport(name, text); err != nil {
		t.Fatal(err)
	}
	if err = saveExport(name, "changed"); err == nil {
		t.Fatal("overwrote config")
	}
	raw, err := os.ReadFile(name)
	if err != nil || string(raw) != text {
		t.Fatal(err)
	}
}

func TestResumeTaskActions(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	tr := remote.Transfer{ID: "test", State: "paused", Name: "sample.bin", Direction: "upload", Remote: "/tmp/sample.bin", Total: 1048576, Completed: 262144, Persisted: true}
	z.transfer(tab.id, tr)
	z.files.tasks = true
	z.snap("resume")
	z.click("clear-jobs", false)
	if len(z.transfers) != 1 {
		t.Fatal("cleared resumable job")
	}
	tr.State = "queued"
	z.transfer(tab.id, tr)
	if !z.transfers[0].busy() {
		t.Fatal("resume skipped")
	}
	tr.State = "done"
	tr.Persisted = false
	z.transfer(tab.id, tr)
	z.click("clear-jobs", false)
	if len(z.transfers) != 0 {
		t.Fatal("completed task not cleared")
	}
}

func TestWorkspaceWithoutSavedPassword(t *testing.T) {
	z := newStudio(t)
	srv, original := z.launch()
	p := original.p
	p.ID = ""
	p.Name = "未保存凭据"
	p, err := z.book.Save(profiles.Draft{Profile: p})
	if err != nil || p.Remembered {
		t.Fatal(err)
	}
	z.closeTab(original, false)
	z.restoreWorkspace(workspace{Name: "手动登录", Layout: 2, Active: 1, Profiles: []string{p.ID, p.ID, "missing"}})
	z.render()
	if len(z.tabs) != 2 || z.active != z.tabs[1] || z.modal == nil || z.modal.kind != "credential" || z.modal.tab != z.tabs[0] {
		t.Fatal("first prompt or selection")
	}
	z.set("secret", "unused")
	z.click("cancel", false)
	z.render()
	if z.modal == nil || z.modal.kind != "credential" || z.modal.tab != z.tabs[1] || z.value("secret") != "" {
		t.Fatal("credential leaked between prompts")
	}
	z.set("secret", srv.Password)
	z.click("apply", false)
	z.wait("manual login", func() bool { return z.active.online() })
	z.render()
	if len(z.tabs) != 2 || z.tabs[0].state != "closed" || z.active != z.tabs[1] || z.modal != nil {
		t.Fatal("stale prompt or duplicate tabs")
	}
	if _, _, err := z.book.Resolve(p.ID, ""); err == nil {
		t.Fatal("stored one-time password")
	}
}

func TestRealTransferRetryAfterTabClose(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	data := bytes.Repeat([]byte("中文\x00file\r\n"), 62003)
	name := filepath.Join(t.TempDir(), "actual-retry.bin")
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	srv.WriteLimit.Store(320000)
	if err := z.remote.Upload(tab.id, "/tmp", name); err != nil {
		t.Fatal(err)
	}
	z.wait("stage interrupted", func() bool { return len(z.transfers) == 1 && !z.transfers[0].busy() })
	job := z.transfers[0]
	if !job.Persisted || job.State != "failed" || job.Completed != 256<<10 {
		t.Fatal(job)
	}
	z.closeTab(tab, false)
	srv.WriteLimit.Store(0)
	z.connect(tab.p, "", nil)
	z.wait("reopened", func() bool { return z.active.online() && z.files.list.Path != "" })
	z.files.tasks = true
	z.render()
	z.click("resume-"+job.ID, false)
	z.wait("retry click", func() bool { return z.transfers[0].State == "done" })
	if z.transfers[0].Persisted || z.transfers[0].tab != z.active.id || len(z.transfers) != 1 {
		t.Fatal(z.transfers[0])
	}
	if err := z.remote.Download(z.active.id, job.Remote, name+".out"); err != nil {
		t.Fatal(err)
	}
	z.wait("round trip", func() bool { return len(z.transfers) == 2 && !z.transfers[0].busy() })
	out, err := os.ReadFile(name + ".out")
	if err != nil || !bytes.Equal(data, out) || z.transfers[0].State != "done" {
		t.Fatal("retry content mismatch", err)
	}
}
