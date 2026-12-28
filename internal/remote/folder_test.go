package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pkg/sftp"
)

func folderSource(t *testing.T) (string, []byte) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "示例 文件夹")
	if err := os.MkdirAll(filepath.Join(parent, "中文", "空目录"), 0700); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 2*transferBlock+857)
	rand.Read(b)
	for name, data := range map[string][]byte{"中文/文件.bin": b, ".env.example": []byte("test-only"), "空文件": nil} {
		if err := os.WriteFile(filepath.Join(parent, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return parent, b
}

func TestFolderLocalEntryUsesHandleMetadata(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "子目录")
	if err := os.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	side := folderSide{root: root}
	// Supply an old directory index timestamp without relying on NTFS timing.
	stale, err := fs.Stat(fstest.MapFS{"子目录": &fstest.MapFile{Mode: fs.ModeDir | 0700}}, "子目录")
	if err != nil {
		t.Fatal(err)
	}
	got, err := side.localEntry(".", stale)
	if err != nil || got.ModTime().Equal(stale.ModTime()) {
		t.Fatalf("stale directory metadata retained: %v", err)
	}
	if err := side.check(context.Background(), itemOf("子目录", got)); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(name, "file.txt")
	if err := os.WriteFile(file, []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	old, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("123"), 0600); err != nil {
		t.Fatal(err)
	}
	fresh, err := side.localEntry("子目录", old)
	if err != nil || fresh.Size() != 3 {
		t.Fatalf("stale size retained: %v", err)
	}
	if err := side.check(context.Background(), itemOf("子目录/file.txt", old)); !errors.Is(err, errTreeChanged) {
		t.Fatal("change after planning accepted", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := side.localEntry("子目录", fresh); !errors.Is(err, errTreeChanged) {
		t.Fatal("type swap accepted", err)
	}
}

func TestFolderWorkers(t *testing.T) {
	one, two := &session{id: "one"}, &session{id: "two"}
	q := transferPool{workers: 4, limit: 4, order: []*session{one, two}, waiting: map[*session][]*job{}}
	folder := func(s *session) *job { return &job{s: s, Transfer: Transfer{Folder: true}} }
	file := &job{s: one}
	q.waiting[one] = []*job{folder(one), folder(one), file}
	q.waiting[two] = []*job{folder(two), folder(two)}
	if q.take().s != one || q.take().s != two || q.take() != file || q.take() != nil || q.activeFolders != 2 {
		t.Fatal("unbounded or blocked file")
	}
	q.activeFolders--
	if j := q.take(); j == nil || !j.Folder {
		t.Fatal("lost waiting folder")
	}
}

func TestFolderRoundTrip(t *testing.T) {
	f, dir := remoteFixture(t)
	source, data := folderSource(t)
	name := filepath.Base(source)
	if err := f.m.Upload("tab", dir, source); err != nil {
		t.Fatal(err)
	}
	up := f.settled()
	if up.State != "done" || !up.Folder || up.Total != int64(len(data)+9) || up.Total != up.Completed || up.Persisted {
		t.Fatalf("upload: %+v", up)
	}
	if err := f.m.UploadFolder("tab", dir, source); err != nil {
		t.Fatal(err)
	}
	if again := f.settled(); again.State != "failed" || again.CanResume() || !strings.Contains(again.Message, "已存在") {
		t.Fatal("merged existing remote", again)
	}
	e := lookupEntry(t, f, dir, name)
	parent := t.TempDir()
	if err := f.m.DownloadFolder("tab", dir, e, parent); err != nil {
		t.Fatal(err)
	}
	down := f.settled()
	if down.State != "done" || !down.Folder || down.Total != up.Total || down.Completed != down.Total {
		t.Fatalf("download: %+v", down)
	}
	root := filepath.Join(parent, name)
	if st, err := os.Stat(filepath.Join(root, "中文", "空目录")); err != nil || !st.IsDir() {
		t.Fatal("lost empty directory", err)
	}
	for _, rel := range []string{"中文/文件.bin", ".env.example", "空文件"} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		want, e := os.ReadFile(filepath.Join(source, rel))
		if err != nil || e != nil || !bytes.Equal(b, want) {
			t.Fatal("content mismatch", rel, err, e)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "空文件"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.m.DownloadFolder("tab", dir, e, parent); err != nil {
		t.Fatal(err)
	}
	if again := f.settled(); again.State != "failed" || again.CanResume() {
		t.Fatal("merged local directory", again)
	}
	if actual, err := os.ReadFile(filepath.Join(root, "空文件")); err != nil || !bytes.Equal(actual, data) {
		t.Fatal("existing file overwritten", err)
	}
	e.Modified++
	if err := f.m.DownloadFolder("tab", dir, e, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if j := f.settled(); j.State != "failed" {
		t.Fatal("stale entry accepted", j)
	}
}

func TestFolderRollback(t *testing.T) {
	for _, mode := range []string{"full", "denied", "cancel", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t, false)
			original := f.m.emit
			if mode == "cancel" || mode == "conflict" {
				f.m.emit = func(event Event) {
					if j, ok := event.Data.(Transfer); ok && j.Folder && j.State == "running" {
						if mode == "cancel" && j.Completed > 0 {
							f.m.Cancel("tab", j.ID)
						}
						if mode == "conflict" && j.Step == "提交完整文件夹" {
							if e := f.m.Mkdir("tab", "/tmp", j.Name); e == nil {
								t.Error("reservation allowed concurrent change")
							}
							f.m.Cancel("tab", j.ID)
						}
					}
					original(event)
				}
			}
			f.open("tab", f.server.Password, true)
			src, _ := folderSource(t)
			if mode == "full" {
				f.server.WriteLimit.Store(40000)
			}
			f.server.DenyWrite.Store(mode == "denied")
			if err := f.m.UploadFolder("tab", "/tmp", src); err != nil {
				t.Fatal(err)
			}
			j := f.settled()
			want := "failed"
			if mode == "cancel" || mode == "conflict" {
				want = "cancelled"
			}
			if j.State != want || !j.Folder || j.Persisted || j.CanResume() {
				t.Fatal(mode, j)
			}
			l, err := f.m.List("tab", "/tmp")
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range l.Entries {
				if e.Name == j.Name || strings.HasPrefix(e.Name, ".hshell-") {
					t.Fatalf("left %q after %s: %+v", e.Name, mode, j)
				}
			}
			if err = f.m.Input("tab", "still-open"); err != nil {
				t.Fatal(err)
			}
			f.readUntil("still-open")
		})
	}
}

func TestFolderNamesAndBounds(t *testing.T) {
	p := folderPlan{items: []folderItem{{dir: true, rel: "."}}}
	seen := map[string]bool{}
	add := func(name string, mode fs.FileMode) error {
		info, err := fs.Stat(fstest.MapFS{name: &fstest.MapFile{Mode: mode}}, name)
		if err != nil {
			return err
		}
		return p.add(".", info, seen)
	}
	if err := add("app.log", 0600); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"APP.LOG", "trailing. ", "bad:name", "bad\\name", "bad\nname", "a*.bin"} {
		if err := add(s, 0600); err == nil {
			t.Fatal("unsafe or duplicate name accepted", s)
		}
	}
	if err := add("special", fs.ModeNamedPipe); err != nil || p.skipped != 1 {
		t.Fatal("special", err)
	}
	p.names = maxFolderNames
	if err := add("over", 0600); err == nil {
		t.Fatal("path budget not enforced")
	}
	d := t.TempDir()
	root, err := os.OpenRoot(d)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanFolder(ctx, folderSide{root: root}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFolderLostRenameAndNoReplay(t *testing.T) {
	f, dir := remoteFixture(t)
	src, data := folderSource(t)
	f.server.DropAfterRename.Store(true)
	if err := f.m.UploadFolder("tab", dir, src); err != nil {
		t.Fatal(err)
	}
	j := f.disconnectedJob()
	if j.State != "unknown" || !j.Folder || j.CanResume() || j.Persisted || f.server.Renames.Load() != 1 {
		t.Fatal("lost acknowledgement misreported", j)
	}
	f.open("fresh", f.server.Password, false)
	if err := f.m.Resume("fresh", j); err == nil {
		t.Fatal("unexpected replay")
	}
	out := filepath.Join(t.TempDir(), "verify.bin")
	if err := f.m.Download("fresh", j.Remote+"/中文/文件.bin", out); err != nil {
		t.Fatal(err)
	}
	if got := f.settled(); got.State != "done" {
		t.Fatal(got)
	}
	if v, e := os.ReadFile(out); e != nil || !bytes.Equal(v, data) || f.server.Renames.Load() != 1 {
		t.Fatal("commit lost or replayed", e)
	}
}

func TestFolderLateChanges(t *testing.T) {
	for _, kind := range []string{"changed-source", "unrelated-entry", "new-target", "cancel-download", "same-size-exchange", "replaced-file"} {
		t.Run(kind, func(t *testing.T) {
			src, _ := folderSource(t)
			f := setup(t, false)
			original := f.m.emit
			f.m.emit = func(ev Event) {
				if j, ok := ev.Data.(Transfer); ok && j.State == "running" && j.Folder {
					var err error
					if j.Direction == "upload" && kind == "changed-source" && j.Step == "核对目录清单" {
						err = os.WriteFile(filepath.Join(src, "空文件"), []byte("new payload"), 0600)
					}
					if j.Direction == "download" && j.Step == "校验文件夹内容" && kind == "same-size-exchange" {
						// Preserve size and timestamp: only the independent read-back can catch this.
						target := filepath.Join(filepath.Dir(j.Local), ".hshell-"+j.ID+".part", ".env.example")
						before, e := os.Stat(target)
						if e != nil {
							t.Error(e)
						} else if err = os.WriteFile(target, []byte("keep this"), 0600); err == nil {
							err = os.Chtimes(target, before.ModTime(), before.ModTime())
						}
					}
					if j.Direction == "download" && j.Step == "核对目录清单" {
						switch kind {
						case "replaced-file":
							err = os.WriteFile(filepath.Join(filepath.Dir(j.Local), ".hshell-"+j.ID+".part", "空文件"), []byte("keep this"), 0600)
						case "unrelated-entry":
							err = os.WriteFile(filepath.Join(filepath.Dir(j.Local), ".hshell-"+j.ID+".part", "foreign.txt"), []byte("keep this"), 0600)
						case "cancel-download":
							f.m.Cancel("tab", j.ID)
						}
					}
					if j.Direction == "download" && j.Step == "提交完整文件夹" && kind == "new-target" {
						err = os.Mkdir(j.Local, 0700)
					}
					if err != nil {
						t.Error(err)
					}
				}
				original(ev)
			}
			f.open("tab", f.server.Password, true)
			if err := f.m.UploadFolder("tab", "/tmp", src); err != nil {
				t.Fatal(err)
			}
			up := f.settled()
			if kind == "changed-source" {
				if up.State != "failed" || f.server.Renames.Load() != 0 {
					t.Fatal("committed stale source", up)
				}
				return
			}
			if up.State != "done" {
				t.Fatal(up)
			}
			dest := t.TempDir()
			if err := f.m.DownloadFolder("tab", "/tmp", lookupEntry(t, f, "/tmp", up.Name), dest); err != nil {
				t.Fatal(err)
			}
			down := f.settled()
			want := "failed"
			if kind == "cancel-download" {
				want = "cancelled"
			}
			if down.State != want {
				t.Fatal("unexpected result", down)
			}
			stage := filepath.Join(dest, ".hshell-"+down.ID+".part")
			kept := map[string]string{"unrelated-entry": "foreign.txt", "replaced-file": "空文件", "same-size-exchange": ".env.example"}
			if name := kept[kind]; name != "" {
				b, e := os.ReadFile(filepath.Join(stage, name))
				if e != nil || string(b) != "keep this" || !strings.Contains(down.Message, "临时目录") {
					t.Fatal("unrelated entry removed", down, e)
				}
			} else if _, err := os.Lstat(stage); !os.IsNotExist(err) {
				t.Fatal("stage left", err)
			}
			if kind == "new-target" {
				if items, e := os.ReadDir(down.Local); e != nil || len(items) > 0 {
					t.Fatal("target replaced", e)
				}
			} else if _, e := os.Stat(down.Local); !os.IsNotExist(e) {
				t.Fatal("unexpected output", e)
			}
		})
	}
}

func TestFolderSkipsRemoteLink(t *testing.T) {
	f, dir := remoteFixture(t)
	_, err := fileOp(f.m, "tab", func(ctx context.Context, c *sftp.Client) (bool, error) {
		return true, c.Symlink(dir+"/readme.txt", dir+"/文档/link")
	})
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err = f.m.DownloadFolder("tab", dir, lookupEntry(t, f, dir, "文档"), dest); err != nil {
		t.Fatal(err)
	}
	j := f.settled()
	if j.State != "done" || !strings.Contains(j.Message, "跳过 1") {
		t.Fatal(j)
	}
	if _, err = os.Lstat(filepath.Join(j.Local, "link")); !os.IsNotExist(err) {
		t.Fatal("symlink followed", err)
	}
}
