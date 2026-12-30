package remote

import (
	"context"
	"path"
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/testssh"
)

func TestDeleteTreeGuards(t *testing.T) {
	if !(Entry{Name: "projects", Kind: "dir"}).CanDeleteTree("/") {
		t.Fatal("custom top-level folders must be available for confirmation")
	}
	for _, target := range []string{"/etc", "/etc/lib", "/home/demo", "/proc/abc", "/run/who", "/sys/a", "/usr/local", "/tmp/.ssh", "/var/lib/mysql", "/home/demo/.config"} {
		if (Entry{Name: path.Base(target), Kind: "dir"}).CanDeleteTree(path.Dir(target)) {
			t.Fatal("unguarded", target)
		}
	}
	for _, e := range []Entry{{Name: "../a", Kind: "dir"}, {Name: "a", Kind: "link"}, {Name: "a", Kind: "special"}, {Name: "a", Kind: "file"}, {Name: "a\nb", Kind: "dir"}} {
		if e.CanDeleteTree("/tmp") {
			t.Fatal(e)
		}
	}
	if !strings.HasPrefix(deleteTreeCommand, "python3 -I -S -c '") || strings.Contains(deleteTreeCommand, "rm -rf") {
		t.Fatal("unexpected helper")
	}
}

func TestDeleteTreeProofAndResults(t *testing.T) {
	f, dir := remoteFixture(t)
	name := "待删除 '$(text)' & ; sample"
	target := path.Join(dir, name)
	if err := f.m.Mkdir("tab", dir, name); err != nil {
		t.Fatal(err)
	}
	if err := f.m.CreateFile("tab", target, "child.txt"); err != nil {
		t.Fatal(err)
	}
	e := lookupEntry(t, f, dir, name)
	if !e.CanDeleteTree(dir) {
		t.Fatal(e)
	}
	changed := e
	changed.Modified++
	if err := f.m.DeleteTree("tab", dir, changed); diag.Of(err, diag.Other) != diag.Stale {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode    int32
		code    diag.Code
		commits int32
	}{
		{0, diag.TreeSupport, 0},
		{testssh.TreeUnsupported, diag.TreeSupport, 0},
		{testssh.TreeRefuse, diag.TreeGuard, 0},
		{testssh.TreeOtherNamespace, diag.TreeGuard, 0},
		{testssh.TreeRecentEdit, diag.Busy, 0},
		{testssh.TreeConfirmEdits, diag.TreeGuard, 0},
		{testssh.TreePartial, diag.TreeIncomplete, 1},
		{testssh.TreeLoseReply, diag.UnknownResult, 1},
		{testssh.TreeFalseSuccess, diag.UnknownResult, 1},
		{testssh.TreeConfirm, "", 1},
	} {
		f.server.TreeMode.Store(tc.mode)
		f.server.TreeCommits.Store(0)
		e = lookupEntry(t, f, dir, name)
		err := f.m.DeleteTree("tab", dir, e)
		if got := diag.Of(err, diag.Other); got != tc.code || f.server.TreeCommits.Load() != tc.commits {
			t.Fatalf("mode %d got %q (%v) commits %d", tc.mode, got, err, f.server.TreeCommits.Load())
		}
		if err != nil {
			lookupEntry(t, f, target, "child.txt")
		}
	}
	if _, err := f.m.List("tab", target); err == nil {
		t.Fatal("target still exists")
	}
	lookupEntry(t, f, dir, "readme.txt")
	if err := f.m.Input("tab", "live"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("live")
}

func TestDeleteTreeInterruptedEditNeedsApproval(t *testing.T) {
	f, dir := remoteFixture(t)
	f.server.TreeMode.Store(testssh.TreeConfirmEdits)
	if err := f.m.Mkdir("tab", dir, "project"); err != nil {
		t.Fatal(err)
	}
	target := path.Join(dir, "project")
	if err := f.m.CreateFile("tab", target, "child.txt"); err != nil {
		t.Fatal(err)
	}
	for _, approve := range []bool{false, true} {
		e := lookupEntry(t, f, dir, "project")
		asked := false
		err := f.m.DeleteTreeWithEditConfirmation("tab", dir, e, func(ctx context.Context) bool {
			_, bounded := ctx.Deadline()
			asked = bounded && ctx.Err() == nil
			return approve
		})
		if !asked {
			t.Fatal("missing confirmation or deadline")
		}
		if !approve {
			if diag.Of(err, diag.Other) != diag.TreeGuard || f.server.TreeCommits.Load() != 0 {
				t.Fatal("declining must preserve the tree", err)
			}
			lookupEntry(t, f, target, "child.txt")
		} else if err != nil || f.server.TreeCommits.Load() != 1 {
			t.Fatal("confirmed removal failed", err)
		}
	}
}

func TestDeleteTreeNeedsSeparateCommandChannel(t *testing.T) {
	f, dir := remoteFixture(t)
	f.server.TreeMode.Store(testssh.TreeConfirm)
	if err := f.m.Mkdir("tab", dir, "keep"); err != nil {
		t.Fatal(err)
	}
	entry := lookupEntry(t, f, dir, "keep")
	f.server.MaxSessions.Store(2) // shell + SFTP, no room for the proof helper
	err := f.m.DeleteTree("tab", dir, entry)
	if diag.Of(err, diag.Other) != diag.ChannelLimit || f.server.TreeRequests.Load() != 0 || f.server.TreeCommits.Load() != 0 {
		t.Fatalf("expected refusal before any request: %v", err)
	}
	lookupEntry(t, f, dir, "keep")
	f.server.MaxSessions.Store(1)
	if _, err := f.m.List("tab", dir); diag.Of(err, diag.Other) != diag.ChannelLimit {
		t.Fatalf("expected an SFTP channel refusal: %v", err)
	}
	f.server.MaxSessions.Store(0)
	lookupEntry(t, f, dir, "keep")
}

func TestDeleteTreeProtectsPausedTransfer(t *testing.T) {
	f := setup(t, false)
	armed := pauseAtFirstBlock(f)
	f.open("tab", f.server.Password, true)
	f.server.TreeMode.Store(testssh.TreeConfirm)
	const dir = "/home/demo"
	local, _ := randomFile(t, "sample.bin")
	armed.Store(true)
	if err := f.m.Upload("tab", dir+"/文档", local); err != nil {
		t.Fatal(err)
	}
	tr := f.settled()
	if !tr.Persisted || tr.State != "paused" {
		t.Fatal(tr)
	}
	e := lookupEntry(t, f, dir, "文档")
	if err := f.m.DeleteTree("tab", dir, e); diag.Of(err, diag.Other) != diag.Busy || f.server.TreeRequests.Load() != 0 {
		t.Fatal("paused transfer exposed", err)
	}
	if err := f.m.Resume("tab", tr); err != nil {
		t.Fatal(err)
	}
	if got := f.settled(); got.State != "done" {
		t.Fatal(got)
	}
}
