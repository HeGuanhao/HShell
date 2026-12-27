package remote

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestParallelBatchResizing(t *testing.T) {
	f := setup(t, false)
	f.open("batch", f.server.Password, true)
	f.m.SetTransferLimit(1)
	for range cap(f.m.slots) {
		f.m.slots <- struct{}{}
	}
	dir := t.TempDir()
	const count = 96
	files := make([]string, count)
	checkPool := func(n int) {
		t.Helper()
		q := &f.m.queue
		q.mu.Lock()
		defer q.mu.Unlock()
		if q.workers != n || len(q.all) != count {
			t.Fatalf("workers %d, jobs %d", q.workers, len(q.all))
		}
	}
	for i := range files {
		name := filepath.Join(dir, fmt.Sprintf("样例-%03d.dat", i))
		files[i] = name
		if err := os.WriteFile(name, bytes.Repeat([]byte{byte(i)}, 4096+i), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if matches, err := f.m.PendingUploads("batch", "/tmp", files); err != nil || len(matches) != 0 {
		t.Fatal(err)
	}
	for _, name := range files {
		if err := f.m.Upload("batch", "/tmp", name); err != nil {
			t.Fatal(err)
		}
	}
	checkPool(1)
	f.m.SetTransferLimit(MaxParallelTransfers)
	checkPool(MaxParallelTransfers)
	f.m.SetTransferLimit(2)
	for range cap(f.m.slots) {
		<-f.m.slots
	}
	for range files {
		if result := f.settled(); result.State != "done" || result.Persisted {
			t.Fatal(result)
		}
	}
	opened := f.server.SFTPOpens.Load()
	if opened < 1 || opened > MaxParallelTransfers {
		t.Fatalf("%d new channels for %d files", opened, count)
	}
	t.Logf("%d transfers used %d SFTP channels", count, opened)
	f.m.SetTransferLimit(MaxParallelTransfers)
	for _, name := range files {
		if err := f.m.Download("batch", "/tmp/"+filepath.Base(name), name+".copy"); err != nil {
			t.Fatal(err)
		}
	}
	for range files {
		if tr := f.settled(); tr.State != "done" || tr.Persisted {
			t.Fatal(tr)
		}
	}
	for i, name := range files {
		b, err := os.ReadFile(name + ".copy")
		if err != nil || !bytes.Equal(b, bytes.Repeat([]byte{byte(i)}, 4096+i)) {
			t.Fatalf("corrupt batch file %d: %v", i, err)
		}
	}
	if tasks, err := f.m.Recover("batch"); err != nil || len(tasks) != 0 {
		t.Fatal("leftovers", err)
	}
	if err := f.m.Input("batch", "alive"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("alive")
}

// Failed in-flight writes may leave non-contiguous bytes on the server.
// Resume must rewrite the entire unacknowledged batch and publish once.
func TestInterruptedLargeWindow(t *testing.T) {
	f := setup(t, false)
	f.open("wide", f.server.Password, true)
	p := filepath.Join(t.TempDir(), "wide.bin")
	data := bytes.Repeat([]byte("round-trip"), 420000)
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	f.server.WriteLimit.Store(transferWindow + (96 << 10))
	if err := f.m.Upload("wide", "/tmp", p); err != nil {
		t.Fatal(err)
	}
	tr := f.settled()
	if !tr.Persisted || tr.Completed != transferWindow || tr.State != "failed" {
		t.Fatal(tr)
	}
	f.server.WriteLimit.Store(0)
	f.server.FileWriteBytes.Store(0)
	if err := f.m.Resume("wide", tr); err != nil {
		t.Fatal(err)
	}
	if done := f.settled(); done.State != "done" || f.server.FileWriteBytes.Load() != int64(len(data))-transferWindow {
		t.Fatal(done)
	}
	if err := f.m.Download("wide", tr.Remote, p+".copy"); err != nil {
		t.Fatal(err)
	}
	if done := f.settled(); done.State != "done" {
		t.Fatal(done)
	}
	b, err := os.ReadFile(p + ".copy")
	if err != nil || !bytes.Equal(b, data) {
		t.Fatal(err)
	}
}
