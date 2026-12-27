package remote

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBoundedQueueAndCrossTabReservations(t *testing.T) {
	f := setup(t, false)
	f.open("one", f.server.Password, true)
	f.open("two", f.server.Password, false)
	q := &f.m.queue
	for range cap(f.m.slots) {
		f.m.slots <- struct{}{}
	}
	dir := t.TempDir()
	type waiting struct{ tab, id string }
	rows := make([]waiting, 0, maxTransferQueue)
	enqueue := func(tab string, i int) error {
		return f.m.Upload(tab, "/tmp", filepath.Join(dir, fmt.Sprintf("queue-%d.bin", i)))
	}
	before := runtime.NumGoroutine()
	for i := range maxTransferQueue {
		tab := "one"
		if i >= MaxFileBatch {
			tab = "two"
		}
		if err := enqueue(tab, i); err != nil {
			t.Fatal(i, err)
		}
		tr := f.wait("transfer").Data.(Transfer)
		if tr.State != "queued" {
			t.Fatal(tr)
		}
		rows = append(rows, waiting{tab, tr.ID})
		if i == MaxFileBatch-1 && enqueue(tab, 1000) == nil {
			t.Fatal("per-tab cap ignored")
		}
	}
	if enqueue("two", 1000) == nil {
		t.Fatal("global cap ignored")
	}
	q.mu.Lock()
	workers := q.workers
	q.mu.Unlock()
	if workers != DefaultParallelTransfers || runtime.NumGoroutine() > before+16 {
		t.Fatal("one worker per queued item", workers, runtime.NumGoroutine()-before)
	}
	s := f.m.get("two")
	for _, target := range []string{"/tmp", "/tmp/queue-0.bin", uploadStage("/tmp/queue-0.bin", rows[0].id)} {
		if release, err := s.reserveChange(target); err == nil {
			release()
			t.Fatal("unprotected path", target)
		}
	}
	last := rows[len(rows)-1]
	f.m.Cancel(last.tab, last.id)
	if got := f.settled(); got.ID != last.id || got.State != "cancelled" {
		t.Fatal(got)
	}
	release, err := f.m.get("one").reserveChange("/tmp/queue-1000.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueue("two", 1000); err == nil || !strings.Contains(err.Error(), "修改") {
		t.Fatal("concurrent mutation was not protected", err)
	}
	release()
	if err := enqueue("two", 0); err == nil || !strings.Contains(err.Error(), "同一目标") {
		t.Fatal("cross-tab duplicate upload", err)
	}
	for _, r := range rows[:len(rows)-1] {
		f.m.Cancel(r.tab, r.id)
	}
	for range len(rows) - 1 {
		if got := f.settled(); got.State != "cancelled" {
			t.Fatal(got)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		q.mu.Lock()
		finished := len(q.all) == 0 && len(q.order) == 0 && len(q.waiting) == 0 && len(q.changes) == 0 && q.workers == 0
		q.mu.Unlock()
		if finished {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queue not drained")
		}
		runtime.Gosched()
	}
	for range cap(f.m.slots) {
		<-f.m.slots
	}
	if err := f.m.Download("one", "/home/demo/readme.txt", filepath.Join(dir, "new")); err != nil {
		t.Fatal(err)
	}
	if done := f.settled(); done.State != "done" {
		t.Fatal(done)
	}
}
