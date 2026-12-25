package remote

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStreamingOutput(t *testing.T) {
	f := setup(t, false)
	f.open("stream", f.server.Password, true)
	f.readUntil("demo@localhost")
	if err := f.m.Input("stream", "\x1b[99~"); err != nil {
		t.Fatal(err)
	}
	var expected, got bytes.Buffer
	for i := range 4096 {
		fmt.Fprintf(&expected, "%d-%s\r\n", i, strings.Repeat("终端", 24))
	}
	count := 0
	for got.Len() < expected.Len() {
		chunk := f.wait("output").Data.([]byte)
		if len(chunk) > 32*1024 {
			t.Fatal("oversized batch")
		}
		got.Write(chunk)
		count++
	}
	if !bytes.Equal(expected.Bytes(), got.Bytes()) {
		t.Fatal("terminal bytes reordered, lost or transcoded")
	}
	t.Logf("4096 lines, %d bytes, %d UI events", got.Len(), count)
	if e := f.m.Input("stream", "final-中文"); e != nil {
		t.Fatal(e)
	}
	f.readUntil("final-中文")
}

func TestStalledRendererDoesNotLeakOrHang(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	reached := make(chan struct{})
	var once sync.Once
	s := &session{ctx: ctx, cancel: cancel, chunks: make(chan []byte, 4), drained: make(chan struct{}), outstanding: make(chan struct{}, 8)}
	s.owner = New(nil, func(e Event) {
		if len(s.outstanding) == cap(s.outstanding) {
			once.Do(func() { close(reached) })
		}
	})
	go s.pump()
	writesDone := make(chan struct{})
	go func() {
		defer close(writesDone)
		data := bytes.Repeat([]byte("x"), 32768)
		for range 5000 {
			if _, e := s.Write(data); e != nil {
				return
			}
		}
	}()
	select {
	case <-reached:
	case <-time.After(3 * time.Second):
		t.Fatal("renderer did not fill")
	}
	select {
	case <-writesDone:
		t.Fatal("producer ran unbounded")
	case <-time.After(time.Millisecond * 25):
	}
	cancel(errStop)
	for _, done := range []chan struct{}{s.drained, writesDone} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("output pump stuck after cancellation")
		}
	}
}

func TestRepeatedSessionCleanup(t *testing.T) {
	if testing.Short() {
		t.Skip("connection churn")
	}
	f := setup(t, false)
	for i := range 15 {
		id := fmt.Sprintf("loop-%d", i)
		f.open(id, f.server.Password, i == 0)
		if _, e := f.m.List(id, "."); e != nil {
			t.Fatal(e)
		}
		if _, e := f.m.Sample(id); e != nil {
			t.Fatal(e)
		}
		f.m.Stop(id)
		f.wait("closed")
		if f.m.Count() != 0 {
			t.Fatal("stale session", i)
		}
		if err := f.m.Input(id, "old"); err == nil {
			t.Fatal("accepted input on closed channel")
		}
	}
}
