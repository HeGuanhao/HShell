package remote

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
)

func TestIdleDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(nil, func(Event) {})
		open := func(id string) *session {
			ctx, cancel := context.WithCancelCause(context.Background())
			s := &session{id: id, owner: m, ctx: ctx, cancel: cancel}
			s.active.Store(true)
			s.setIdle(m.idleTimeout)
			m.sessions[id] = s
			return s
		}
		elapse := func(d time.Duration) { time.Sleep(d); synctest.Wait() }
		m.SetIdleTimeout(30 * time.Minute)
		one, two := open("one"), open("two")
		elapse(29 * time.Minute)
		m.Activity("one")
		two.send("output", []byte("log\n"))
		if two.ctx.Err() != nil {
			t.Fatal("premature expiry")
		}
		elapse(time.Minute)
		if diag.Of(context.Cause(two.ctx), diag.SSH) != diag.Idle || one.ctx.Err() != nil {
			t.Fatal("input was not per-session")
		}
		m.SetIdleTimeout(0)
		elapse(3 * 24 * time.Hour)
		if one.ctx.Err() != nil {
			t.Fatal("never timed out")
		}
		m.SetIdleTimeout(time.Minute)
		if err := one.beginFile(); err != nil {
			t.Fatal(err)
		}
		if err := one.beginFile(); err != nil {
			t.Fatal(err)
		}
		elapse(time.Hour)
		one.endFile()
		m.SetIdleTimeout(5 * time.Minute)
		elapse(time.Hour)
		one.endFile()
		elapse(5*time.Minute - time.Nanosecond)
		if one.ctx.Err() != nil {
			t.Fatal("timeout during file activity or before renewed interval")
		}
		elapse(time.Nanosecond)
		if diag.Of(context.Cause(one.ctx), diag.SSH) != diag.Idle {
			t.Fatal("did not rearm")
		}
	})
}

func TestIdleRealSession(t *testing.T) {
	f := setup(t, false)
	f.open("busy", f.server.Password, true)
	// Reserve all transfer slots to hold a real upload in its queue.
	for range cap(f.m.slots) {
		f.m.slots <- struct{}{}
	}
	if err := f.m.Upload("busy", "/tmp", filepath.Join(t.TempDir(), "waiting.txt")); err != nil {
		t.Fatal(err)
	}
	job := f.wait("transfer").Data.(Transfer)
	f.m.SetIdleTimeout(200 * time.Millisecond)
	time.Sleep(380 * time.Millisecond)
	if _, err := f.m.ready("busy"); err != nil {
		t.Fatal("queued upload was disconnected")
	}
	f.m.Cancel("busy", job.ID)
	if done := f.settled(); done.State != "cancelled" {
		t.Fatal(done)
	}
	for range cap(f.m.slots) {
		<-f.m.slots
	}
	closed := f.wait("closed")
	if closed.ID != "busy" || closed.Code != diag.Idle || closed.Unexpected {
		t.Fatalf("idle disconnect reported as a network error: %+v", closed)
	}
	f.m.SetIdleTimeout(0)
	f.open("again", f.server.Password, false)
	if err := f.m.Input("again", "after"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("after")
}
