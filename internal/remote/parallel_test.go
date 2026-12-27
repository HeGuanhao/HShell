package remote

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Hold files after the first acknowledged write. This distinguishes actual
// simultaneous transfers from workers merely waiting for a channel.
func (f *fixture) holdWrites(sessionID string) func() {
	gate := make(chan struct{})
	emit := f.m.emit
	f.m.emit = func(e Event) {
		emit(e)
		if tr, ok := e.Data.(Transfer); ok && e.ID == sessionID && tr.State == "running" && tr.Completed > 0 && tr.Step == "" {
			<-gate
		}
	}
	return sync.OnceFunc(func() { close(gate) })
}

func (f *fixture) firstWrite() Transfer {
	f.t.Helper()
	for {
		tr := f.wait("transfer").Data.(Transfer)
		if tr.State == "running" && tr.Completed > 0 && tr.Step == "" {
			return tr
		}
		if tr.State != "running" && tr.State != "queued" {
			f.t.Fatal("unexpected early result", tr)
		}
	}
}

func TestParallelTransferChannels(t *testing.T) {
	for _, sessions := range []int32{10, 2} {
		t.Run(fmt.Sprintf("MaxSessions=%d", sessions), func(t *testing.T) {
			f := setup(t, false)
			f.server.MaxSessions.Store(sessions)
			const count = 21
			release := f.holdWrites("parallel")
			defer release()
			f.open("parallel", f.server.Password, true)
			s := f.m.get("parallel")
			dir := t.TempDir()
			for i := range count {
				filename := filepath.Join(dir, fmt.Sprintf("file-%02d", i))
				if err := os.WriteFile(filename, bytes.Repeat([]byte{byte(i)}, transferWindow+137+i), 0600); err != nil {
					t.Fatal(err)
				}
				if err := f.m.Upload("parallel", "/tmp", filename); err != nil {
					t.Fatal(err)
				}
			}
			live := make(map[string]bool)
			var first Transfer
			check := func(n int) {
				t.Helper()
				for len(live) < n {
					tr := f.firstWrite()
					if len(live) == 0 {
						first = tr
					}
					if tr.Completed != transferBlock || live[tr.ID] {
						t.Fatal("unexpected first write", tr)
					}
					live[tr.ID] = true
				}
				q := &f.m.queue
				q.mu.Lock()
				defer q.mu.Unlock()
				if q.limit != n || q.workers != n || len(f.m.slots) != n || len(q.waiting[s]) != count-n {
					t.Fatalf("limit %d workers %d active %d queued %d", q.limit, q.workers, len(f.m.slots), len(q.waiting[s]))
				}
			}
			f.m.SetTransferLimit(0)
			f.m.SetTransferLimit(21)
			check(10)
			f.m.SetTransferLimit(20)
			check(20)
			opened := f.server.SFTPOpens.Load()
			if opened < 1 || opened > maxTransferChannels || opened >= int64(sessions) {
				t.Fatalf("unexpected number of SFTP subsystems: %d", opened)
			}
			t.Logf("20 uploads acknowledged data on %d SFTP channels, 1 queued", opened)
			if err := f.m.Input("parallel", "responsive"); err != nil {
				t.Fatal(err)
			}
			f.readUntil("responsive")
			if sessions == 10 {
				if _, err := f.m.List("parallel", "/tmp"); err != nil {
					t.Fatal(err)
				}
			}
			f.m.SetTransferLimit(2)
			f.m.Pause("parallel", first.ID)
			// Exercise the delayed interrupt while other files use the same pipe.
			deadline := time.Now().Add(3 * time.Second)
			for {
				s.transfers.mu.Lock()
				var expired bool
				for _, c := range s.transfers.streams {
					for j, overdue := range c.users {
						expired = expired || (j.ID == first.ID && overdue)
					}
				}
				s.transfers.mu.Unlock()
				if expired {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("pause did not reach channel")
				}
				time.Sleep(5 * time.Millisecond)
			}
			release()
			var paused Transfer
			for range count {
				tr := f.settled()
				if tr.ID == first.ID {
					paused = tr
				} else if tr.State != "done" || tr.Persisted {
					t.Fatal(tr)
				}
			}
			if paused.State != "paused" || !paused.Persisted || paused.Completed != transferBlock {
				t.Fatal(paused)
			}
			if err := f.m.Resume("parallel", paused); err != nil {
				t.Fatal(err)
			}
			if tr := f.settled(); tr.State != "done" || tr.Persisted {
				t.Fatal(tr)
			}
			if f.server.Renames.Load() != count {
				t.Fatal("missing or repeated commit")
			}
			if tasks, err := f.m.Recover("parallel"); err != nil || len(tasks) != 0 {
				t.Fatal("leftover checkpoints", tasks, err)
			}
		})
	}
}

func TestTransferBuffer(t *testing.T) {
	for _, tc := range []struct{ active, want int }{
		{1, transferWindow}, {6, transferWindow}, {10, transferWindow / 2},
		{12, transferWindow / 2}, {13, transferBlock}, {20, transferBlock},
	} {
		if n := transferBuffer(8<<30, tc.active); n != tc.want || transferBuffer(37, tc.active) != 37 {
			t.Fatalf("active %d: %d", tc.active, n)
		}
	}
}

func TestCancelParallelUploads(t *testing.T) {
	f := setup(t, false)
	f.server.MaxSessions.Store(6)
	f.m.SetTransferLimit(20)
	release := f.holdWrites("cancel")
	defer release()
	f.open("cancel", f.server.Password, true)
	dir := t.TempDir()
	for i := range 20 {
		local := filepath.Join(dir, fmt.Sprintf("cancel-%02d", i))
		if err := os.WriteFile(local, bytes.Repeat([]byte{byte(i)}, 4096), 0600); err != nil {
			t.Fatal(err)
		}
		if err := f.m.Upload("cancel", "/tmp", local); err != nil {
			t.Fatal(err)
		}
	}
	ids := make([]string, 20)
	for i := range ids {
		ids[i] = f.firstWrite().ID
	}
	// Simulate the server not having released the last closed channel yet.
	f.server.RefuseNext.Store(true)
	for _, id := range ids {
		f.m.Cancel("cancel", id)
	}
	release()
	for range ids {
		if tr := f.settled(); tr.State != "cancelled" || tr.Persisted {
			t.Errorf("cancel: %s %s", tr.State, tr.Message)
		}
	}
	if list, err := f.m.List("cancel", "/tmp"); err != nil || len(list.Entries) != 0 {
		t.Fatalf("temporary uploads remaining: %d (%v)", len(list.Entries), err)
	}
}

func TestParallelMixedReconnect(t *testing.T) {
	f := setup(t, false)
	f.server.MaxSessions.Store(3)
	f.m.SetTransferLimit(20)
	release := f.holdWrites("mixed")
	defer release()
	dir := t.TempDir()
	local := func(i int) string { return filepath.Join(dir, fmt.Sprintf("mixed-%d", i)) }
	remote := func(i int) string { return "/tmp/" + filepath.Base(local(i)) }
	data := func(i int) []byte { return bytes.Repeat([]byte{byte(i + 1)}, 2*transferBlock+137+i) }

	f.open("seed", f.server.Password, true)
	for i := range 20 {
		if err := os.WriteFile(local(i), data(i), 0600); err != nil {
			t.Fatal(err)
		}
		if i < 10 {
			if err := f.m.Upload("seed", "/tmp", local(i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range 10 {
		if tr := f.settled(); tr.State != "done" {
			t.Fatal(tr)
		}
	}
	f.m.Stop("seed")
	f.wait("closed")

	f.open("mixed", f.server.Password, false)
	for i := range 10 {
		if err := f.m.Download("mixed", remote(i), local(i)+".copy"); err != nil {
			t.Fatal(err)
		}
		if err := f.m.Upload("mixed", "/tmp", local(i+10)); err != nil {
			t.Fatal(err)
		}
	}
	for range 20 {
		if tr := f.firstWrite(); tr.Completed != transferBlock {
			t.Fatal(tr)
		}
	}
	f.server.Drop()
	f.wait("closed")
	release()
	for range 20 {
		if tr := f.settled(); !tr.Persisted || !tr.CanResume() || tr.Completed != transferBlock {
			t.Fatal(tr)
		}
	}

	f.open("again", f.server.Password, false)
	tasks, err := f.m.Recover("again")
	if err != nil || len(tasks) != 20 {
		t.Fatalf("recovered %d tasks: %v", len(tasks), err)
	}
	f.server.FileWriteBytes.Store(0)
	var remaining int64
	for _, tr := range tasks {
		if tr.Direction == "upload" {
			remaining += tr.Total - tr.Completed
		}
		if err := f.m.Resume("again", tr); err != nil {
			t.Fatal(err)
		}
	}
	for range tasks {
		if tr := f.settled(); tr.State != "done" || tr.Persisted {
			t.Fatal(tr)
		}
	}
	if n := f.server.FileWriteBytes.Load(); n != remaining {
		t.Fatalf("wrote %d bytes after reconnect, expected %d", n, remaining)
	}
	for i := 10; i < 20; i++ {
		if err := f.m.Download("again", remote(i), local(i)+".copy"); err != nil {
			t.Fatal(err)
		}
	}
	for range 10 {
		if tr := f.settled(); tr.State != "done" {
			t.Fatal(tr)
		}
	}
	for i := range 20 {
		if b, err := os.ReadFile(local(i) + ".copy"); err != nil || !bytes.Equal(b, data(i)) {
			t.Fatalf("file %d did not match: %v", i, err)
		}
	}
	if tasks, err := f.m.Recover("again"); err != nil || len(tasks) != 0 {
		t.Fatal("stale checkpoints", tasks, err)
	}
}

func TestParallelCancelStalledSetup(t *testing.T) {
	f := setup(t, false)
	f.open("stalled", f.server.Password, true)
	f.m.SetTransferLimit(20)
	f.server.StallSFTP.Store(true)
	s := f.m.get("stalled")
	dir := t.TempDir()
	var ids []string
	for i := range 20 {
		if err := f.m.Download("stalled", "/home/demo/readme.txt", filepath.Join(dir, fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	for len(ids) < 20 {
		if tr := f.wait("transfer").Data.(Transfer); tr.State == "running" {
			ids = append(ids, tr.ID)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for f.server.SFTPOpens.Load() < maxTransferChannels {
		if time.Now().After(deadline) {
			t.Fatal("expected four opening subsystems")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, id := range ids {
		f.m.Cancel("stalled", id)
	}
	for range ids {
		if tr := f.settled(); tr.State != "cancelled" || tr.Persisted {
			t.Fatal(tr)
		}
	}
	for len(s.streamSlots) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("stalled SFTP subsystem leaked")
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.server.StallSFTP.Store(false)
	if err := f.m.Input("stalled", "still-online"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("still-online")
	if err := f.m.Download("stalled", "/home/demo/readme.txt", filepath.Join(dir, "retry")); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "done" {
		t.Fatal(tr)
	}
}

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
	if opened < 1 || opened > maxTransferChannels {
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
