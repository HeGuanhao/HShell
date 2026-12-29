package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFailedLoginCanRetry(t *testing.T) {
	f := setup(t, false)
	if err := f.m.Open("bad", f.p.ID, "wrong-secret", 90, 25); err != nil {
		t.Fatal(err)
	}
	f.wait("host")
	if err := f.m.Answer("bad", true); err != nil {
		t.Fatal(err)
	}
	msg := f.wait("closed").Data.(string)
	if !strings.Contains(msg, "登录失败") || strings.Contains(msg, "wrong-secret") || f.m.Count() != 0 {
		t.Fatal("login failure not handled", msg, f.m.Count())
	}
	f.open("retry", f.server.Password, false)
	if err := f.m.Open("retry", f.p.ID, f.server.Password, 90, 25); err == nil {
		t.Fatal("duplicate tab accepted")
	}
	f.server.Drop()
	msg = f.wait("closed").Data.(string)
	if !strings.Contains(msg, "连接") {
		t.Fatalf("unexpected disconnection message %q", msg)
	}
}

func TestCancelActiveUploadAndProtectDownload(t *testing.T) {
	f := setup(t, false)
	original := f.m.emit
	f.m.emit = func(e Event) {
		if j, ok := e.Data.(Transfer); ok && j.State == "running" && j.Completed > 0 {
			f.m.Cancel(e.ID, j.ID)
		}
		original(e)
	}
	f.open("stream", f.server.Password, true)
	dir := t.TempDir()
	local := filepath.Join(dir, "cancel.bin")
	if err := os.WriteFile(local, bytes.Repeat([]byte("hello"), 250000), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Upload("stream", "/tmp", local); err != nil {
		t.Fatal(err)
	}
	if tr := f.transfer(); tr.State != "cancelled" || tr.Completed <= 0 {
		t.Fatal(tr)
	}
	if l, err := f.m.List("stream", "/tmp"); err != nil || len(l.Entries) != 0 {
		t.Fatal("temporary file survived cancellation", err, l)
	}
	// Existing destinations are rejected before reading any data, so the
	// cancellation callback cannot have fired for this first attempt.
	f.server.FileReadBytes.Store(0)
	if err := f.m.Download("stream", "/home/demo/readme.txt", local); err != nil {
		t.Fatal(err)
	}
	if tr := f.transfer(); tr.State != "failed" || !strings.Contains(tr.Message, "已存在") || tr.Persisted || tr.Completed != 0 || f.server.FileReadBytes.Load() != 0 {
		t.Fatal("did not refuse existing local target early", tr)
	}
	// Exercise a real in-flight cancellation independently.
	if err := f.m.Download("stream", "/home/demo/readme.txt", local+".new"); err != nil {
		t.Fatal(err)
	}
	if tr := f.transfer(); tr.State != "cancelled" || tr.Completed <= 0 || tr.Persisted {
		t.Fatal("did not clean up a cancelled download", tr)
	}
	if data, err := os.ReadFile(local); err != nil || len(data) != 1250000 {
		t.Fatal("cancelled download replaced target", err, len(data))
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("partial download left behind: %v %v", entries, err)
	}
	if err := f.m.Input("stream", "shell-live"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("shell-live")
}

func TestEmptyFiles(t *testing.T) {
	f := setup(t, false)
	f.open("tab", f.server.Password, true)
	local := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(local, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Upload("tab", "/tmp", local); err != nil {
		t.Fatal(err)
	}
	if tr := f.transfer(); tr.State != "done" || tr.Total != 0 {
		t.Fatal(tr)
	}
	if err := f.m.Download("tab", "/tmp/empty.txt", local+".copy"); err != nil {
		t.Fatal(err)
	}
	if tr := f.transfer(); tr.State != "done" || tr.Total != 0 {
		t.Fatal(tr)
	}
	if stat, err := os.Stat(local + ".copy"); err != nil || stat.Size() != 0 {
		t.Fatal(err)
	}
}

func TestConcurrentTabsAndShutdown(t *testing.T) {
	f := setup(t, false)
	f.open("one", f.server.Password, true)
	f.open("two", f.server.Password, false)
	if f.m.Count() != 2 {
		t.Fatal(f.m.Count())
	}
	const marker = "second-tab-marker"
	if err := f.m.Input("two", marker); err != nil {
		t.Fatal(err)
	}
	f.m.Stop("one")
	var two strings.Builder
	closed := false
	timeout := time.After(5 * time.Second)
	for !closed || !strings.Contains(two.String(), marker) {
		select {
		case e := <-f.events:
			switch e.Kind {
			case "output":
				data := string(e.Data.([]byte))
				if e.ID == "two" {
					two.WriteString(data)
				} else if strings.Contains(data, marker) {
					t.Fatal("cross-tab output")
				}
			case "closed":
				if e.ID != "one" {
					t.Fatal(e)
				}
				closed = true
			}
		case <-timeout:
			t.Fatal("tab isolation failed")
		}
	}
	if _, err := f.m.List("two", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.Sample("two"); err != nil {
		t.Fatal(err)
	}
	f.m.Shutdown()
	if f.m.Count() != 0 {
		t.Fatal("leftover sessions")
	}
	if e := f.m.Open("late", f.p.ID, f.server.Password, 80, 24); !errors.Is(e, errClosed) {
		t.Fatal(e)
	}
}

func TestMonitorOutputAndErrorLimits(t *testing.T) {
	var output limitedOutput
	reader := io.LimitReader(strings.NewReader(strings.Repeat("Z", 300000)), 300000)
	n, err := io.Copy(&output, reader)
	if n != 300000 || err != nil || output.Len() != (128<<10) {
		t.Fatal(n, err, output.Len())
	}
	if len(friendly(fmt.Errorf("%s", strings.Repeat("x", 5000)))) > 1030 {
		t.Fatal("unbounded message")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	j := &job{ctx: canceled, Transfer: Transfer{Total: 1}}
	if err := j.writeBlocks(nil, nil, sha256.New(), make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := hashRange(canceled, sha256.New(), nil, 1, make([]byte, 1), nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
