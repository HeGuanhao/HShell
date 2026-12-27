package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
)

// Leave the loopback server up but replace the whole client process. Each
// crash happens after all data arrived and *before* the intent to rename.
// The new process must ignore the uncheckpointed tail in both directions.
func TestCheckpointSurvivesProcessExit(t *testing.T) {
	f := setup(t, false)
	book := f.m.book
	root := book.Directory()
	p, err := book.Save(profiles.Draft{Profile: f.p, Secret: f.server.Password, Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = book.Trust(p.Address(), "", f.server.Fingerprint); err != nil {
		t.Fatal(err)
	}
	f.m.Shutdown()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, (5<<20)+47)
	rand.Read(data)
	if err = os.WriteFile(filepath.Join(root, "file.dat"), data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"upload", "verify-upload", "download", "verify-download"} {
		ctx, stop := context.WithTimeout(t.Context(), 35*time.Second)
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestCheckpointChild$", "-test.timeout=30s")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "HSHELL_CHECKPOINT_TEST="+step)
		f.server.FileReadBytes.Store(0)
		f.server.FileWriteBytes.Store(0)
		out, e := cmd.CombinedOutput()
		stop()
		if strings.HasPrefix(step, "verify-") {
			if e != nil {
				t.Fatalf("%s: %v %s", step, e, out)
			}
		} else {
			var exit *exec.ExitError
			if !errors.As(e, &exit) || exit.ExitCode() != 44 {
				t.Fatalf("missing expected stop %s: %v %s", step, e, out)
			}
		}
		if step == "verify-upload" && f.server.FileWriteBytes.Load() != int64(len(data))-(4<<20) {
			t.Fatalf("unnecessary upload after restart: %d", f.server.FileWriteBytes.Load())
		}
		t.Logf("fresh process %s, SFTP reads %d, writes %d", step, f.server.FileReadBytes.Load(), f.server.FileWriteBytes.Load())
	}
	if n := f.server.FileReadBytes.Load(); n != int64(len(data))-(4<<20)+(32<<10) {
		t.Fatalf("wrong trusted offset, received %d bytes", n)
	}
	out, err := os.ReadFile(filepath.Join(root, "result.dat"))
	if err != nil || !bytes.Equal(data, out) {
		t.Fatal("cross-process round trip mismatch", err)
	}
	if files, err := os.ReadDir(filepath.Join(root, "transfers")); err != nil || len(files) > 0 {
		t.Fatal("unfinished checkpoint cleanup", err)
	}
}

func TestCheckpointChild(t *testing.T) {
	step := os.Getenv("HSHELL_CHECKPOINT_TEST")
	if step == "" {
		t.Skip("parent test starts this helper in a dedicated process")
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Match testing.T.TempDir when a builder isolates its Go scratch area.
	temp := os.Getenv("GOTMPDIR")
	if temp == "" {
		temp = os.TempDir()
	}
	if rel, err := filepath.Rel(temp, root); err != nil || !filepath.IsLocal(rel) || !strings.HasPrefix(rel, "TestCheckpointSurvivesProcessExit") {
		t.Fatal("not a test temp directory")
	}
	book, err := profiles.Load(filepath.Join(root, "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	rows := book.List()
	if len(rows) != 1 || rows[0].Host != "127.0.0.1" || rows[0].User != "demo" || rows[0].Auth != "password" || rows[0].JumpID != "" || !rows[0].Remembered || book.Fingerprint(rows[0].Address()) == "" {
		t.Fatal("invalid loopback fixture")
	}
	f := &fixture{t: t, p: rows[0], events: make(chan Event, 256)}
	f.m = New(book, func(e Event) {
		if tr, ok := e.Data.(Transfer); ok && tr.Step == "校验完整文件" && !strings.HasPrefix(step, "verify-") {
			os.Exit(44)
		}
		if e.Kind == "output" {
			f.m.Ack(e.ID)
		}
		f.events <- e
	})
	defer f.m.Shutdown()
	f.open("restart", "", false)
	switch step {
	case "upload":
		err = f.m.Upload("restart", "/tmp", filepath.Join(root, "file.dat"))
	case "download":
		err = f.m.Download("restart", "/tmp/file.dat", filepath.Join(root, "result.dat"))
	case "verify-download", "verify-upload":
		tasks, e := f.m.Recover("restart")
		if e != nil || len(tasks) != 1 || tasks[0].Completed != 4<<20 || tasks[0].State != "paused" || "verify-"+tasks[0].Direction != step {
			t.Fatal("wrong checkpoint", tasks, e)
		}
		if step == "verify-upload" {
			file := filepath.Join(root, "file.dat")
			matches, e := f.m.PendingUploads("restart", "/tmp", []string{file})
			if e != nil || matches[file].ID != tasks[0].ID {
				t.Fatal("lost upload on re-selection", e)
			}
			err = f.m.Resume("restart", matches[file])
		} else {
			err = f.m.Resume("restart", tasks[0])
		}
	default:
		t.Fatal("invalid helper role")
	}
	if err != nil {
		t.Fatal(err)
	}
	tr := f.settled()
	if tr.State != "done" || tr.Persisted {
		t.Fatal(tr)
	}
}
