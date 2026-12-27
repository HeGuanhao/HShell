package remote

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
)

func TestReselectUploadAfterHalfwayDisconnect(t *testing.T) {
	f := setup(t, false)
	f.open("first", f.server.Password, true)
	data := make([]byte, 8<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "半途断线.bin")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	const half = 4 << 20
	f.server.FileWriteBytes.Store(0) // exclude the fixture's built-in example files
	f.server.DropWriteAt.Store(half)
	if err := f.m.Upload("first", "/tmp", file); err != nil {
		t.Fatal(err)
	}
	first := f.disconnectedJob()
	if first.Completed != half || !first.Persisted || f.server.FileWriteBytes.Load() != half {
		t.Fatalf("expected 4 MiB on server, got %d confirmed %d", f.server.FileWriteBytes.Load(), first.Completed)
	}
	root := f.m.book.Directory()
	f.m.Shutdown()
	f.server.DropWriteAt.Store(0)
	f.server.FileWriteBytes.Store(0)
	book, err := profiles.Load(filepath.Join(root, "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.m = New(book, func(event Event) { f.events <- event })
	t.Cleanup(f.m.Shutdown)
	f.open("new-client", f.server.Password, false)
	if got, err := f.m.PendingUploads("new-client", "/other", []string{file}); err != nil || len(got) != 0 {
		t.Fatal("matched another directory", err)
	}
	other := filepath.Join(t.TempDir(), filepath.Base(file))
	if _, err := f.m.PendingUploads("new-client", "/tmp", []string{other}); diag.Of(err, diag.Other) != diag.Checkpoint {
		t.Fatal("unrelated local source reused checkpoint", err)
	}
	if _, err := f.m.PendingUploads("new-client", "/tmp", []string{file, file}); diag.Of(err, diag.Other) != diag.Busy {
		t.Fatal("duplicate target", err)
	}
	got, err := f.m.PendingUploads("new-client", "/tmp", []string{file, file + ".new"})
	if err != nil || len(got) != 1 || got[file].ID != first.ID || got[file].Completed != half || f.server.FileWriteBytes.Load() != 0 {
		t.Fatal("offer altered transfer or lost offset", err)
	}
	if err := f.m.Resume("new-client", got[file]); err != nil {
		t.Fatal(err)
	}
	final := f.settled()
	written := f.server.FileWriteBytes.Load()
	if final.State != "done" || final.Persisted || written != half || final.ID != first.ID {
		t.Fatalf("resume %s wrote %d bytes", final.State, written)
	}
	if err := f.m.Download("new-client", first.Remote, file+".out"); err != nil {
		t.Fatal(err)
	}
	if downloaded := f.settled(); downloaded.State != "done" {
		t.Fatal(downloaded.State)
	}
	out, err := os.ReadFile(file + ".out")
	if err != nil || !bytes.Equal(data, out) {
		t.Fatal("resumed upload mismatch", err)
	}
	if tasks, err := f.m.Recover("new-client"); err != nil || len(tasks) != 0 {
		t.Fatal("stale checkpoints", err)
	}
	t.Logf("8 MiB verified byte for byte, durable offset %d, resumed SFTP writes %d", first.Completed, written)
}
