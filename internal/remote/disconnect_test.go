package remote

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func (f *fixture) disconnectedJob() Transfer {
	f.t.Helper()
	deadline := time.After(6 * time.Second)
	var job Transfer
	closed := false
	for !closed || job.ID == "" {
		select {
		case e := <-f.events:
			if e.Kind == "closed" {
				closed = true
			}
			if tr, ok := e.Data.(Transfer); ok && tr.State != "running" && tr.State != "queued" {
				job = tr
			}
		case <-deadline:
			f.t.Fatal("missing disconnect or transfer completion", closed, job)
		}
	}
	return job
}

func TestDisconnectReason(t *testing.T) {
	f := setup(t, false)
	f.open("user", f.server.Password, true)
	f.m.Stop("user")
	f.m.AbortInput("user") // a pending write may notice a user stop
	if e := f.wait("closed"); e.Unexpected || e.Data != errStop.Error() {
		t.Fatal("manual stop misclassified", e)
	}
	f.open("input", f.server.Password, false)
	f.m.AbortInput("input")
	if e := f.wait("closed"); !e.Unexpected || e.Data == errStop.Error() {
		t.Fatal("failed input reported as a manual stop", e)
	}
	if err := f.m.Open("login", f.p.ID, "incorrect", 100, 24); err != nil {
		t.Fatal(err)
	}
	if e := f.wait("closed"); e.Unexpected {
		t.Fatal("login failure reported as a lost session")
	}
}

func TestNetworkLossResumeBothDirections(t *testing.T) {
	f := setup(t, false)
	var armed atomic.Bool
	before := f.m.emit
	f.m.emit = func(e Event) {
		if tr, ok := e.Data.(Transfer); ok && tr.State == "running" && tr.Completed > 0 && tr.Completed < tr.Total && armed.CompareAndSwap(true, false) {
			f.server.Drop()
		}
		before(e)
	}
	f.open("a", f.server.Password, true)
	file, data := randomFile(t, "drop.dat")
	finishOnNewSession := func(id string) Transfer {
		t.Helper()
		interrupted := f.disconnectedJob()
		if !interrupted.Persisted || interrupted.Completed < 1 || interrupted.Completed >= interrupted.Total {
			t.Fatal(interrupted)
		}
		f.open(id, f.server.Password, false)
		tasks, err := f.m.Recover(id)
		if err != nil || len(tasks) != 1 || tasks[0].ID != interrupted.ID {
			t.Fatal(tasks, err)
		}
		if err = f.m.Resume(id, tasks[0]); err != nil {
			t.Fatal(err)
		}
		complete := f.settled()
		if complete.State != "done" || complete.Persisted {
			t.Fatal(complete)
		}
		return complete
	}
	armed.Store(true)
	if err := f.m.Upload("a", "/tmp", file); err != nil {
		t.Fatal(err)
	}
	upload := finishOnNewSession("b")
	armed.Store(true)
	if err := f.m.Download("b", upload.Remote, file+".copy"); err != nil {
		t.Fatal(err)
	}
	finishOnNewSession("c")
	got, err := os.ReadFile(file + ".copy")
	if err != nil || !bytes.Equal(data, got) {
		t.Fatal("reconnected file did not match", err)
	}
}

func TestMissingStageCannotRestartSilently(t *testing.T) {
	f := setup(t, false)
	armed := pauseAtFirstBlock(f)
	f.open("one", f.server.Password, true)
	local, _ := randomFile(t, "src.dat")
	if err := f.m.Upload("one", "/tmp", local); err != nil {
		t.Fatal(err)
	}
	done := f.settled()
	if done.State != "done" {
		t.Fatal(done)
	}
	armed.Store(true)
	if err := f.m.Download("one", done.Remote, local+".out"); err != nil {
		t.Fatal(err)
	}
	paused := f.settled()
	cp := f.checkpoint(paused)
	if err := os.Remove(cp.temp()); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Resume("one", paused); err != nil {
		t.Fatal(err)
	}
	failed := f.settled()
	if failed.State != "failed" || !failed.Persisted {
		t.Fatal(failed)
	}
	if _, err := os.Stat(cp.Local); !os.IsNotExist(err) {
		t.Fatal("download silently restarted")
	}
	if err := f.m.Discard("one", failed); err != nil {
		t.Fatal(err)
	}
	if j := f.settled(); j.State != "cancelled" || j.Persisted {
		t.Fatal(j)
	}
}

// A failed attempt to discard a staging file must never be a "retry
// upload" action, even if a stale button is clicked after reconnect.
func TestInterruptedCleanupOnlyRetriesCleanup(t *testing.T) {
	f := setup(t, false)
	armed := pauseAtFirstBlock(f)
	f.open("one", f.server.Password, true)
	src, _ := randomFile(t, "cancel.dat")
	armed.Store(true)
	if err := f.m.Upload("one", "/tmp", src); err != nil {
		t.Fatal(err)
	}
	j := f.settled()
	rec := f.checkpoint(j)
	f.server.DisableSFTP.Store(true)
	if err := f.m.Discard("one", j); err != nil {
		t.Fatal(err)
	}
	failed := f.settled()
	if failed.State != "cleanup" || failed.CanResume() || !failed.Persisted {
		t.Fatal(failed)
	}
	f.server.DisableSFTP.Store(false)
	next, err := f.m.Recover("one")
	if err != nil || len(next) != 1 || next[0].State != "cleanup" || f.m.Resume("one", next[0]) == nil {
		t.Fatal(next, err)
	}
	if err = f.m.Resume("one", j); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "cleanup" {
		t.Fatal("resubmitted cleanup as upload", tr)
	}
	if err = f.m.Discard("one", next[0]); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "cancelled" || tr.Persisted {
		t.Fatal(tr)
	}
	if _, err = os.Stat(f.m.recordPath(rec.ID)); !os.IsNotExist(err) {
		t.Fatal("record not removed", err)
	}
	l, err := f.m.List("one", "/tmp")
	if err != nil || len(l.Entries) != 0 {
		t.Fatal("staging survived or final file recreated", l, err)
	}
}

func TestUploadPermissionAndOutOfSpace(t *testing.T) {
	f := setup(t, false)
	f.open("one", f.server.Password, true)
	src, data := randomFile(t, "full.dat")
	f.server.DenyWrite.Store(true)
	if err := f.m.Upload("one", "/tmp", src); err != nil {
		t.Fatal(err)
	}
	denied := f.settled()
	if denied.State != "failed" || denied.Persisted || !denied.CanResume() {
		t.Fatal(denied)
	}
	f.server.DenyWrite.Store(false)
	f.server.WriteLimit.Store(transferBlock + 39000)
	if err := f.m.Resume("one", denied); err != nil {
		t.Fatal(err)
	}
	full := f.settled()
	if full.State != "failed" || !full.Persisted || full.Completed != transferBlock {
		t.Fatal("unconfirmed data acknowledged", full)
	}
	rec, err := f.m.readRecord(full.ID)
	if err != nil || rec.Offset != transferBlock {
		t.Fatal(err)
	}
	ch, err := f.m.get("one").openFiles(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	if _, err = ch.Stat(full.Remote); !os.IsNotExist(err) {
		t.Fatal("destination committed early", err)
	}
	f.server.WriteLimit.Store(0)
	if err = f.m.Resume("one", full); err != nil {
		t.Fatal(err)
	}
	if done := f.settled(); done.State != "done" || done.Persisted {
		t.Fatal(done)
	}
	if err = f.m.Download("one", full.Remote, src+".out"); err != nil {
		t.Fatal(err)
	}
	if done := f.settled(); done.State != "done" {
		t.Fatal(done)
	}
	if got, err := os.ReadFile(src + ".out"); err != nil || !bytes.Equal(data, got) {
		t.Fatal("wrong content after retry", err)
	}
}

func TestDownloadResumeNetworkRangeAndCorruptLocalStage(t *testing.T) {
	f := setup(t, false)
	armed := pauseAtFirstBlock(f)
	f.open("one", f.server.Password, true)
	src, data := randomFile(t, "resume-range.bin")
	if err := f.m.Upload("one", "/tmp", src); err != nil {
		t.Fatal(err)
	}
	up := f.settled()
	if up.State != "done" {
		t.Fatal(up)
	}
	armed.Store(true)
	if err := f.m.Download("one", up.Remote, src+".out"); err != nil {
		t.Fatal(err)
	}
	j := f.settled()
	c := f.checkpoint(j)
	prefix := bytes.Clone(data[:c.Offset])
	prefix[1] ^= 1
	if err := os.WriteFile(c.temp(), prefix, 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Resume("one", j); err != nil {
		t.Fatal(err)
	}
	failed := f.settled()
	if failed.State != "failed" || !failed.Persisted {
		t.Fatal(failed)
	}
	if _, err := os.Stat(c.Local); !os.IsNotExist(err) {
		t.Fatal("file was published despite local corruption")
	}
	if err := os.WriteFile(c.temp(), data[:c.Offset], 0600); err != nil {
		t.Fatal(err)
	}
	f.server.FileReadBytes.Store(0)
	if err := f.m.Resume("one", failed); err != nil {
		t.Fatal(err)
	}
	if done := f.settled(); done.State != "done" {
		t.Fatal(done)
	}
	if n := f.server.FileReadBytes.Load(); n != c.Total-c.Offset+(32<<10) {
		t.Fatal("unexpected SFTP bytes", n, c.Total, c.Offset)
	}
	if out, err := os.ReadFile(c.Local); err != nil || !bytes.Equal(out, data) {
		t.Fatal(err)
	}
}

func TestLostFinalRenameReplyVerifiesWithoutReplay(t *testing.T) {
	f := setup(t, false)
	f.open("one", f.server.Password, true)
	src, data := randomFile(t, "committed-one.bin")
	f.server.DropAfterRename.Store(true)
	before := f.server.Renames.Load()
	if err := f.m.Upload("one", "/tmp", src); err != nil {
		t.Fatal(err)
	}
	lost := f.disconnectedJob()
	if lost.State != "unknown" || !lost.Persisted || f.server.Renames.Load() != before+1 {
		t.Fatal(lost)
	}
	f.open("two", f.server.Password, false)
	list, err := f.m.Recover("two")
	if err != nil || len(list) != 1 || list[0].State != "unknown" {
		t.Fatal(list, err)
	}
	if err = f.m.Resume("two", list[0]); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "done" || tr.Persisted || f.server.Renames.Load() != before+1 {
		t.Fatal("rename was replayed", tr)
	}
	if err = f.m.Download("two", lost.Remote, src+".out"); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "done" {
		t.Fatal(tr)
	}
	if b, err := os.ReadFile(src + ".out"); err != nil || !bytes.Equal(data, b) {
		t.Fatal("wrong target after reconciliation", err)
	}
}

func TestCanceledListingReleasesSlotAfterOpen(t *testing.T) {
	f := setup(t, false)
	f.open("one", f.server.Password, true)
	f.server.StallReadDir.Store(true)
	s := f.m.get("one")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := f.m.ListContext(ctx, "one", "/tmp"); result <- err }()
	deadline := time.Now().Add(time.Second)
	for f.server.ReadingDir.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.server.ReadingDir.Load() == 0 {
		t.Fatal("listing did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel was returned as %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel blocked on SFTP")
	}
	if len(s.fileSlots) > 0 {
		t.Fatal("listing slot not released")
	}
	f.server.StallReadDir.Store(false)
	if err := f.m.Input("one", "alive"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("alive")
	if _, err := f.m.List("one", "/tmp"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(4 * time.Second)
	for len(s.streamSlots) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond * 5)
	}
	if len(s.streamSlots) != 0 {
		t.Fatal("bridge still active")
	}
}
