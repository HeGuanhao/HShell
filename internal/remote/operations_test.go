package remote

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func remoteFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := setup(t, false)
	f.open("tab", f.server.Password, true)
	return f, "/home/demo"
}

func lookupEntry(t *testing.T, f *fixture, dir, name string) Entry {
	t.Helper()
	l, err := f.m.List("tab", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range l.Entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatal("missing file", name)
	return Entry{}
}

func TestFileOperations(t *testing.T) {
	f, dir := remoteFixture(t)
	for _, n := range []string{"", "..", "a/b", "../report.csv", "bad\nfile", "readme.txt"} {
		if err := f.m.CreateFile("tab", dir, n); err == nil {
			t.Fatal("unexpected create", n)
		}
	}
	name := "配置文件 ' 本地.ini"
	if err := f.m.CreateFile("tab", dir, name); err != nil {
		t.Fatal(err)
	}
	e := lookupEntry(t, f, dir, name)
	if e.Size != 0 || e.Kind != "file" {
		t.Fatal("expected empty file", e)
	}
	if err := f.m.Chmod("tab", dir, e, 01000); err == nil {
		t.Fatal("accepted special bits")
	}
	if err := f.m.Chmod("tab", dir, e, 0600); err != nil {
		t.Fatal(err)
	}
	if check := lookupEntry(t, f, dir, name); check.Perm != 0600 {
		t.Fatal("server did not apply requested mode", check)
	}
	if err := f.m.Chmod("tab", dir, e, 0777); err == nil {
		t.Fatal("stale permissions accepted")
	}
	if err := f.m.DeleteEmptyDir("tab", dir, e); err == nil {
		t.Fatal("cannot remove a file via RMDIR")
	}
	if err := f.m.Mkdir("tab", dir, "仅空目录"); err != nil {
		t.Fatal(err)
	}
	folder := lookupEntry(t, f, dir, "仅空目录")
	if err := f.m.CreateFile("tab", dir+"/仅空目录", "test.txt"); err != nil {
		t.Fatal(err)
	}
	if err := f.m.DeleteEmptyDir("tab", dir, lookupEntry(t, f, dir, folder.Name)); err == nil {
		t.Fatal("non-empty directory removed")
	}
	inner := lookupEntry(t, f, dir+"/仅空目录", "test.txt")
	if err := f.m.DeleteFile("tab", dir+"/仅空目录", inner); err != nil {
		t.Fatal(err)
	}
	if err := f.m.DeleteEmptyDir("tab", dir, lookupEntry(t, f, dir, folder.Name)); err != nil {
		t.Fatal(err)
	}
}

func TestDocumentReadSaveAndConflicts(t *testing.T) {
	f, dir := remoteFixture(t)
	read := func() Document {
		t.Helper()
		d, err := f.m.ReadDocument("tab", dir, lookupEntry(t, f, dir, "readme.txt"), "")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := read()
	if d.Text != "HShell 测试文件\n" || d.Format() != "UTF-8 · CRLF" || d.ReadOnly != "" {
		t.Fatal(d)
	}
	if err := f.m.SaveDocument("tab", dir, d, "新配置\r\n第 2 行\r\n"); err != nil {
		t.Fatal(err)
	}
	latest := read()
	if latest.Text != "新配置\n第 2 行\n" || latest.Entry.Perm != d.Entry.Perm || !latest.CRLF {
		t.Fatal("edited data did not round trip", latest)
	}
	if err := f.m.SaveDocument("tab", dir, d, "stale"); err == nil {
		t.Fatal("stale edit replaced data")
	}
	latest.digest[0] ^= 1
	if err := f.m.SaveDocument("tab", dir, latest, "conflict"); err == nil {
		t.Fatal("same size replacement ignored")
	}
	if read().Text != latest.Text {
		t.Fatal("conflict lost data")
	}
	l, err := f.m.List("tab", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range l.Entries {
		if strings.HasPrefix(e.Name, ".hshell-edit-") {
			t.Fatal("scratch leaked", e.Name)
		}
	}
}

func TestDocumentCodecs(t *testing.T) {
	gb, _ := simplifiedchinese.GB18030.NewEncoder().String("编码中文\r\n")
	for _, v := range []string{"", "\ufeff有 BOM\r\n", "无 BOM\n", "hello", gb} {
		d, err := decodeDocument(Entry{Size: int64(len(v))}, []byte(v), "")
		if err != nil || d.ReadOnly != "" {
			t.Fatal(err, d)
		}
		b, err := d.Encode(d.Text)
		if err != nil || string(b) != v {
			t.Fatal("codec roundtrip", err, d.Format())
		}
	}
	for _, b := range [][]byte{{0, 'a', 'b'}, []byte("a\r\nb\n"), bytes.Repeat([]byte("a"), previewSize)} {
		n := len(b)
		if n == previewSize {
			n = MaxTextSize + 1
		}
		d, err := decodeDocument(Entry{Size: int64(n)}, b, "")
		if err != nil || d.ReadOnly == "" {
			t.Fatal("expected read only", err)
		}
		if _, err = d.Encode("bad"); err == nil {
			t.Fatal("saved a read-only document")
		}
	}
}

func TestArchiveCancellationAndChangedTarget(t *testing.T) {
	f, dir := remoteFixture(t)
	// Keep this job in the transfer queue until the cancellation request arrives.
	for range cap(f.m.slots) {
		f.m.slots <- struct{}{}
	}
	defer func() {
		for range cap(f.m.slots) {
			<-f.m.slots
		}
	}()
	e := lookupEntry(t, f, dir, "readme.txt")
	c, err := f.m.get("tab").openFiles(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = readPrefix(t.Context(), c.Client, dir+"/"+e.Name, e.Size-1, e.Size-1); err == nil {
		t.Fatal("ignored a newly appended byte")
	}
	dest := filepath.Join(t.TempDir(), "existing.zip")
	if err = os.WriteFile(dest, []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = f.m.Archive("tab", dir, e, dest); err != nil {
		t.Fatal(err)
	}
	queued := f.wait("transfer").Data.(Transfer)
	if queued.State != "queued" {
		t.Fatal(queued)
	}
	if err = f.m.DeleteFile("tab", dir, e); err == nil {
		t.Fatal("active archive was not protected")
	}
	for _, pair := range [][3]string{
		{dir, e.Name, "renamed.txt"},
		{dir, "report.csv", e.Name},
		{"/home", "demo", "other"},
	} {
		if err = f.m.Rename("tab", pair[0], pair[1], pair[2]); err == nil || !strings.Contains(err.Error(), "正在传输") {
			t.Fatal("rename overlapped a transfer", pair, err)
		}
	}
	f.m.Cancel("tab", queued.ID)
	if j := f.transfer(); j.State != "cancelled" {
		t.Fatal(j)
	}
	if b, _ := os.ReadFile(dest); string(b) != "kept" {
		t.Fatal("cancelled archive replaced existing ZIP")
	}
	files, _ := os.ReadDir(filepath.Dir(dest))
	if len(files) != 1 {
		t.Fatal("temporary file leaked")
	}
}

func TestArchive(t *testing.T) {
	f, dir := remoteFixture(t)
	out := filepath.Join(t.TempDir(), "压缩包.zip")
	e := lookupEntry(t, f, "/home", "demo")
	if err := f.m.Archive("tab", "/home", e, out); err != nil {
		t.Fatal(err)
	}
	j := f.transfer()
	if j.State != "done" || j.Total == 0 || j.Total != j.Completed {
		t.Fatal(j)
	}
	z, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, name := range []string{"demo/配置示例.yaml", "demo/.profile", "demo/readme.txt", "demo/report.csv"} {
		r, err := z.Open(name)
		if err != nil {
			t.Fatal(name, err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(b) != "HShell 测试文件\r\n" {
			t.Fatal("invalid archive content", err)
		}
	}
	if _, err = z.Open("demo/文档"); err != nil {
		t.Fatal("empty subfolder missing", err)
	}
	bad := lookupEntry(t, f, dir, "report.csv")
	bad.Size++
	save := filepath.Join(t.TempDir(), "original.zip")
	if err = os.WriteFile(save, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = f.m.Archive("tab", dir, bad, save); err != nil {
		t.Fatal(err)
	}
	if job := f.transfer(); job.State != "failed" {
		t.Fatal(job)
	}
	if b, _ := os.ReadFile(save); string(b) != "old" {
		t.Fatal("failed ZIP replaced an existing file")
	}
	for _, n := range []string{"a/b", "../a", "..", "b:c", "ab\\cd", "abc.", "a*", "a\tb", "a\x01", "test\u202etxt"} {
		if archiveNameOK(n) {
			t.Fatal("unsafe zip name", n)
		}
	}
}
