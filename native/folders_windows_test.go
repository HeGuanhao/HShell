package main

import (
	"fmt"
	"github.com/HeGuanhao/HShell/internal/remote"
	"testing"
)

func TestLargeFolderReuse(t *testing.T) {
	f := fileView{}
	f.list.Path = "/data/项目"
	f.list.Entries = append(f.list.Entries, remote.Entry{Name: ".cache", Kind: "dir"})
	for i := range 10000 {
		f.list.Entries = append(f.list.Entries, remote.Entry{Name: fmt.Sprintf("folder-%05d", i), Kind: "dir"})
	}
	f.cache(f.list)
	f.expanded["/"] = true
	f.expanded["/data"] = true
	f.expanded[f.list.Path] = true
	first := f.treeRows(false)
	if len(first) != 4098 || first[2].name != "项目" || first[3].name != "folder-00000" {
		t.Fatal("unexpected hierarchy", len(first))
	}
	if alloc := testing.AllocsPerRun(50, func() { _ = f.treeRows(false) }); alloc != 0 {
		t.Fatalf("repeated draw allocated %.1f times", alloc)
	}
	if n := len(f.treeRows(true)); n != 4099 {
		t.Fatalf("hidden entry missing %d", n)
	}
	for i := range 50 {
		f.cache(remote.Listing{Path: fmt.Sprintf("/other/%d", i), Entries: f.list.Entries[:500]})
	}
	total := 0
	for _, b := range f.branchCache {
		total += len(b.folders)
	}
	if len(f.branchCache) > 32 || total > 8192 {
		t.Fatalf("cache grew to %d branches / %d folders", len(f.branchCache), total)
	}
}
