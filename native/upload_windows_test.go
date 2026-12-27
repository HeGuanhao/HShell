package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadPickerResumeConsent(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	local := filepath.Join(t.TempDir(), "测试上传.bin")
	data := bytes.Repeat([]byte("test"), 128<<10)
	if err := os.WriteFile(local, data, 0600); err != nil {
		t.Fatal(err)
	}
	dir := z.files.list.Path
	srv.WriteLimit.Store(256 << 10)
	if err := z.remote.Upload(tab.id, dir, local); err != nil {
		t.Fatal(err)
	}
	z.wait("upload interrupted", func() bool { return len(z.transfers) == 1 && !z.transfers[0].busy() })
	before := z.transfers[0]
	if before.Completed != 256<<10 || !before.Persisted {
		t.Fatal("missing checkpoint")
	}
	srv.WriteLimit.Store(0)
	srv.FileWriteBytes.Store(0)
	asked := 0
	prompt := func(title, body string) bool {
		if !strings.Contains(title, "断点") || !strings.Contains(body, before.Remote) || !strings.Contains(body, "50.0%") {
			t.Fatal("unclear resume prompt")
		}
		asked++
		return asked == 2
	}
	z.planUploads(tab, dir, []string{local}, prompt)
	z.wait("decline", func() bool { return asked == 1 })
	if srv.FileWriteBytes.Load() != 0 || !z.transfers[0].Persisted {
		t.Fatal("declining changed the task")
	}
	z.planUploads(tab, dir, []string{local}, prompt)
	z.wait("continue", func() bool { return asked == 2 && z.transfers[0].State == "done" })
	if len(z.transfers) != 1 || z.transfers[0].ID != before.ID || srv.FileWriteBytes.Load() != 256<<10 {
		t.Fatal("picker created a duplicate upload")
	}
}
