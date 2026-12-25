package main

import (
	"os"
	"runtime"
	"testing"
	"time"
)

// This interval belongs only to the benchmark. No sleeps, forced GC or
// resource limits are added to the packaged application.
func (z *studio) settle() {
	z.metric("before idle warm-up")
	end := time.NewTimer(2500 * time.Millisecond)
	defer end.Stop()
	for {
		select {
		case fn := <-z.work:
			fn()
		case <-end.C:
			z.drain()
			if z.remote.Count() != 0 {
				z.t.Fatal("session remained open during warm-up")
			}
			return
		}
	}
}

// Isolate lazy desktop initialization: only one session is created here.
// Log the process counters while idle without opening any more connections.
func TestIdleResourceBaseline(t *testing.T) {
	if os.Getenv("HSHELL_CYCLES") == "" {
		t.Skip("opt-in desktop resource test")
	}
	z := newStudio(t)
	start := time.Now()
	_, tab := z.launch()
	z.closeTab(tab, false)
	z.render()
	z.metric("closed")
	stamp := time.NewTicker(250 * time.Millisecond)
	defer stamp.Stop()
	for range 16 {
		<-stamp.C
		z.drain()
		t.Logf("idle at %v sessions=%d procs=%d %s", time.Since(start).Round(time.Millisecond), z.remote.Count(), runtime.GOMAXPROCS(0), readFootprint())
	}
	if z.remote.Count() != 0 {
		t.Fatal("residual SSH connection")
	}
}
