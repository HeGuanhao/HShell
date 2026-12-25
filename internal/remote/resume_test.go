package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
)

func (f *fixture) settled() Transfer {
	f.t.Helper()
	for {
		j := f.wait("transfer").Data.(Transfer)
		if j.State != "queued" && j.State != "running" {
			return j
		}
	}
}

func pauseAtFirstBlock(f *fixture) *atomic.Bool {
	before := f.m.emit
	armed := new(atomic.Bool)
	f.m.emit = func(e Event) {
		if j, ok := e.Data.(Transfer); ok && j.State == "running" && j.Completed > 0 && j.Completed < j.Total && armed.CompareAndSwap(true, false) {
			f.m.Pause(e.ID, j.ID)
		}
		before(e)
	}
	return armed
}

func randomFile(t *testing.T, name string) (string, []byte) {
	t.Helper()
	data := make([]byte, 2*transferBlock+579)
	rand.Read(data)
	local := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(local, data, 0600); err != nil {
		t.Fatal(err)
	}
	return local, data
}

func (f *fixture) checkpoint(j Transfer) *checkpoint {
	f.t.Helper()
	rec, err := f.m.readRecord(j.ID)
	if err != nil || rec.Offset < 1 || rec.Offset >= rec.Total || !j.Persisted || j.State != "paused" || j.Completed != rec.Offset {
		f.t.Fatalf("checkpoint inconsistent %v %+v", err, j)
	}
	raw, err := os.ReadFile(f.m.recordPath(j.ID))
	if err != nil || bytes.Contains(raw, []byte(j.Name)) || bytes.Contains(raw, []byte(f.p.User)) || bytes.Contains(raw, []byte(f.server.Password)) {
		f.t.Fatal("unprotected checkpoint", err)
	}
	return rec
}

func TestResumeAcrossRestartAndVerifyBytes(t *testing.T) {
	f := setup(t, false)
	armed := pauseAtFirstBlock(f)
	f.open("one", f.server.Password, true)
	local, data := randomFile(t, "中断续传.bin")
	armed.Store(true)
	if err := f.m.Upload("one", "/tmp", local); err != nil {
		t.Fatal(err)
	}
	paused := f.settled()
	rec := f.checkpoint(paused)
	if rec.Prefix != sha256.Sum256(data[:rec.Offset]) {
		t.Fatal("unchecked prefix")
	}
	// Simulate a later write arriving before a missing block. The length
	// looks complete, but only the recorded contiguous prefix is trusted.
	ch, err := f.m.get("one").openFiles(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	file, err := ch.OpenFile(rec.temp(), os.O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteAt([]byte("bad"), rec.Total-3); err != nil {
		t.Fatal(err)
	}
	file.Close()
	ch.Close()
	f.m.Shutdown()
	book, err := profiles.Load(filepath.Join(f.m.book.Directory(), "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	second := New(book, func(e Event) { f.events <- e })
	t.Cleanup(second.Shutdown)
	f.m = second
	armed = pauseAtFirstBlock(f)
	f.open("two", f.server.Password, false)
	tasks, err := f.m.Recover("two")
	if err != nil || len(tasks) != 1 || tasks[0].ID != paused.ID || tasks[0].Completed != rec.Offset {
		t.Fatal(tasks, err)
	}
	wrong := tasks[0]
	wrong.owner.HostKey = "different"
	if f.m.Resume("two", wrong) == nil {
		t.Fatal("host identity not checked")
	}
	if err = f.m.Resume("two", tasks[0]); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "done" || tr.Persisted {
		t.Fatal(tr)
	}
	dest := local + ".copy"
	armed.Store(true)
	if err = f.m.Download("two", paused.Remote, dest); err != nil {
		t.Fatal(err)
	}
	tr := f.settled()
	cp := f.checkpoint(tr)
	if _, err = os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("destination visible before commit")
	}
	if err = f.m.Resume("two", tr); err != nil {
		t.Fatal(err)
	}
	if next := f.settled(); next.State != "done" {
		t.Fatal(next)
	}
	out, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(data, out) {
		t.Fatal("round trip corrupt", err)
	}
	if _, err = os.Stat(cp.temp()); !os.IsNotExist(err) {
		t.Fatal("download stage survives commit")
	}
	if list, err := f.m.Recover("two"); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestChangedSourceCorruptPartAndCleanup(t *testing.T) {
	f := setup(t, false)
	armed := pauseAtFirstBlock(f)
	f.open("one", f.server.Password, true)
	local, data := randomFile(t, "verify.bin")
	st, _ := os.Stat(local)
	armed.Store(true)
	if err := f.m.Upload("one", "/tmp", local); err != nil {
		t.Fatal(err)
	}
	paused := f.settled()
	rec := f.checkpoint(paused)
	// Change only untransferred bytes, preserving size and mtime.
	data[len(data)-1] ^= 1
	if err := os.WriteFile(local, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(local, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Resume("one", paused); err != nil {
		t.Fatal(err)
	}
	failed := f.settled()
	if failed.State != "failed" || !strings.Contains(failed.Message, "源文件") {
		t.Fatal(failed)
	}
	data[len(data)-1] ^= 1
	os.WriteFile(local, data, 0600)
	os.Chtimes(local, st.ModTime(), st.ModTime())
	ch, err := f.m.get("one").openFiles(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	part, err := ch.OpenFile(rec.temp(), os.O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.WriteAt([]byte{data[0] ^ 1}, 0); err != nil {
		t.Fatal(err)
	}
	part.Close()
	if err = f.m.Resume("one", failed); err != nil {
		t.Fatal(err)
	}
	failed = f.settled()
	if failed.State != "failed" || !strings.Contains(failed.Message, "校验失败") {
		t.Fatal(failed)
	}
	if err = f.m.Discard("one", failed); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "cancelled" || tr.Persisted {
		t.Fatal(tr)
	}
	if _, err = ch.Stat(rec.temp()); !os.IsNotExist(err) {
		t.Fatal("stage survived", err)
	}
	if _, err = ch.Stat(rec.Remote); !os.IsNotExist(err) {
		t.Fatal("target changed")
	}
}

func TestUnknownCommitAndNoSilentReplace(t *testing.T) {
	f := setup(t, false)
	f.open("one", f.server.Password, true)
	local, data := randomFile(t, "target")
	s := f.m.get("one")
	c := &checkpoint{Version: 1, ID: rand.Text(), Owner: s.identity(), Direction: "download", Local: local, Remote: "/home/demo/readme.txt", Total: int64(len(data)), Offset: int64(len(data)), Source: sha256.Sum256(data), Prefix: sha256.Sum256(data), Committing: true}
	if err := profiles.WriteConfig(f.m.recordPath(c.ID), c); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Resume("one", c.task()); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "done" || tr.Persisted {
		t.Fatal(tr)
	}
	c.Source[0] ^= 1
	if err := profiles.WriteConfig(f.m.recordPath(c.ID), c); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Resume("one", c.task()); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "unknown" || !tr.Persisted {
		t.Fatal(tr)
	}
	if err := f.m.Download("one", c.Remote, local); err != nil {
		t.Fatal(err)
	}
	if tr := f.settled(); tr.State != "failed" {
		t.Fatal(tr)
	}
	if b, err := os.ReadFile(local); err != nil || !bytes.Equal(b, data) {
		t.Fatal("overwrote an existing file")
	}
}

func TestOperationClassificationAndQueueRotation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	state := new(requestState)
	if !errors.Is(operationError(ctx, state, io.ErrClosedPipe), context.Canceled) {
		t.Fatal("cancel")
	}
	state.sent.Store(true)
	if !errors.Is(operationError(ctx, state, io.ErrClosedPipe), ErrOutcomeUnknown) || operationError(ctx, state, nil) != nil {
		t.Fatal("unknown outcome")
	}
	a, b := new(session), new(session)
	first, next, other := new(job), new(job), new(job)
	pool := transferPool{order: []*session{a, b}, waiting: map[*session][]*job{a: {first, next}, b: {other}}, workers: 1}
	if pool.take() != first || pool.take() != other || pool.take() != next || pool.take() != nil || pool.workers != 0 {
		t.Fatal("round-robin order")
	}
}

func TestSFTPStallIsolatedFromShell(t *testing.T) {
	f := setup(t, false)
	f.open("one", f.server.Password, true)
	f.server.StallSFTP.Store(true)
	s := f.m.get("one")
	for range 3 {
		ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
		start := time.Now()
		fc, err := s.openFiles(ctx, false)
		cancel()
		if fc != nil {
			fc.Close()
		}
		if err == nil || time.Since(start) > 2*time.Second {
			t.Fatal(err)
		}
	}
	f.server.StallSFTP.Store(false)
	if err := f.m.Input("one", "still-live"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("still-live")
	if _, err := f.m.List("one", "/tmp"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(s.streamSlots) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(s.streamSlots) > 0 {
		t.Fatal("subsystem still held")
	}
}

func TestLocalDestinationAppearsAtCommit(t *testing.T) {
	f := setup(t, false)
	local := filepath.Join(t.TempDir(), "race.txt")
	before := f.m.emit
	occupied := make(chan error, 1)
	f.m.emit = func(e Event) {
		if tr, ok := e.Data.(Transfer); ok && tr.Step == "安全提交" && tr.Direction == "download" {
			occupied <- os.WriteFile(local, []byte("other writer"), 0600)
		}
		before(e)
	}
	f.open("one", f.server.Password, true)
	if err := f.m.Download("one", "/home/demo/readme.txt", local); err != nil {
		t.Fatal(err)
	}
	got := f.settled()
	select {
	case err := <-occupied:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("never reached commit", got)
	}
	if got.State != "failed" || !got.Persisted {
		t.Fatal(got)
	}
	if err := f.m.Discard("one", got); err != nil {
		t.Fatal(err)
	}
	if end := f.settled(); end.State != "cancelled" || end.Persisted {
		t.Fatal(end)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "other writer" {
		t.Fatal("replaced another application's file", err)
	}
}
