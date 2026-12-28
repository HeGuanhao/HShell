package main

import (
	"os"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Run with HSHELL_UI_TEST=1 and HSHELL_MONITOR_LOAD=1 on a desktop. The
// loopback ssh.Server is in-process. This measures client+fixture CPU, not
// command execution on a Linux host. There is no wait between samples.
func TestMonitorFootprint(t *testing.T) {
	if os.Getenv("HSHELL_MONITOR_LOAD") != "1" {
		t.Skip("opt-in monitoring cost measurement")
	}
	z := newStudio(t)
	server, tab := z.launch()
	z.dimensions(1364, 821, 96)
	poll := func() {
		z.sample()
		z.wait("poll", func() bool { return !tab.sampling })
		if tab.stats == nil || tab.sampleError != "" {
			t.Fatal("missing statistics", tab.sampleError)
		}
		z.render()
	}
	cpu := func() time.Duration { return processCPU(t, windows.CurrentProcess()) }
	for range 12 {
		poll()
	}
	measure := func() testFootprint { runtime.GC(); runtime.GC(); return readFootprint() }
	t.Log("warm", measure())
	const n = 120
	for r := range 3 {
		before := server.Samples()
		var m1, m2 runtime.MemStats
		runtime.ReadMemStats(&m1)
		start, initial := time.Now(), cpu()
		for range n {
			poll()
		}
		used, elapsed := cpu()-initial, time.Since(start)
		runtime.ReadMemStats(&m2)
		if got := server.Samples() - before; got != n {
			t.Fatalf("got %d exec channels for %d polls", got, n)
		}
		t.Logf("run=%d pollCount=%d cpu=%.3f ms/poll elapsed=%.3f ms/poll alloc=%.2f KiB/poll %s", r+1, n, float64(used)/1e6/n, float64(elapsed)/1e6/n, float64(m2.TotalAlloc-m1.TotalAlloc)/1024/n, measure())
	}
}
