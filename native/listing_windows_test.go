package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSFTPLargeDirectoryAndFreshNavigation(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	n := int32(4097)
	if os.Getenv("HSHELL_LARGE_DIR") == "1" {
		n = 100000
	}
	srv.DirectoryRows.Store(n)
	z.loadFiles("/tmp", "go")
	deadline := time.Now().Add(4 * time.Second)
	for srv.DirectoryBatches.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no READDIR traffic")
		}
		time.Sleep(time.Millisecond)
	}
	z.loadFiles("/home/demo", "go")
	z.wait("superseding listing", func() bool { return !z.files.loading && !z.files.filtering })
	if z.files.list.Path != "/home/demo" || len(z.files.list.Entries) > 100 {
		t.Fatal("obsolete listing replaced navigation")
	}
	before := srv.DirectoryBatches.Load()
	start := time.Now()
	z.loadFiles("/tmp", "go")
	tab.term.SendText("parallel-echo\r\n")
	z.wait("shell while receiving packets", func() bool { return strings.Contains(tab.term.String(), "parallel-echo") })
	echo := time.Since(start)
	z.wait("full list", func() bool { return !z.files.loading && !z.files.filtering })
	elapsed := time.Since(start)
	entries := z.files.list.Entries
	if z.files.list.Path != "/tmp" || len(entries) != int(n) || len(z.files.shown) != int(n) {
		t.Fatal("missing entries", len(entries), len(z.files.shown), z.notice)
	}
	for i, idx := range z.files.shown {
		if entries[idx].Size != int64(i) {
			t.Fatal("wrong natural order", i, entries[idx])
		}
	}
	z.render()
	query := fmt.Sprintf("归档-%d", n-1)
	z.set("filter", "归档-1")
	z.set("filter", query)
	z.wait("newest search", func() bool { return !z.files.filtering })
	if len(z.files.shown) != 1 || entries[z.files.shown[0]].Name != query+".log" {
		t.Fatal("stale file filter", len(z.files.shown))
	}
	z.set("filter", "")
	z.sortFiles(3, true)
	z.wait("time order", func() bool { return !z.files.filtering })
	if len(z.files.shown) != int(n) || entries[z.files.shown[0]].Size != int64(n-1) {
		t.Fatal("descending time order")
	}
	t.Logf("rows=%d server blocks=%d list and natural sort=%s echo=%s", n, srv.DirectoryBatches.Load()-before, elapsed, echo)
}
