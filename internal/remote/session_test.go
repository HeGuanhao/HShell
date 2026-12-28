package remote

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/testssh"
	"golang.org/x/crypto/ssh"
)

type fixture struct {
	t      *testing.T
	server *testssh.Server
	m      *Manager
	p      profiles.Profile
	events chan Event
}

func setup(t *testing.T, key bool) *fixture {
	t.Helper()
	dir := t.TempDir()
	book, e := profiles.Load(filepath.Join(dir, "connections.json"))
	if e != nil {
		t.Fatal(e)
	}
	p := profiles.Profile{User: "demo", Host: "127.0.0.1", Auth: "password", Encoding: "utf-8"}
	var allowed ssh.PublicKey
	if key {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if allowed, err = ssh.NewPublicKey(pub); err != nil {
			t.Fatal(err)
		}
		block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "testing", []byte("测试口令"))
		if err != nil {
			t.Fatal(err)
		}
		p.Auth = "key"
		p.KeyPath = filepath.Join(dir, "id_ed25519")
		if err = os.WriteFile(p.KeyPath, pem.EncodeToMemory(block), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv, e := testssh.Start(allowed)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(srv.Close)
	p.Port = srv.Port
	p, e = book.Save(profiles.Draft{Profile: p})
	if e != nil {
		t.Fatal(e)
	}
	f := &fixture{t: t, server: srv, p: p, events: make(chan Event, 8192)}
	f.m = New(book, func(e Event) {
		if e.Kind == "output" {
			e.Data = bytes.Clone(e.Data.([]byte))
			f.m.Ack(e.ID)
		}
		f.events <- e
	})
	t.Cleanup(f.m.Shutdown)
	return f
}

func (f *fixture) wait(kind string) Event {
	f.t.Helper()
	end := time.After(8 * time.Second)
	for {
		select {
		case e := <-f.events:
			if e.Kind == kind {
				return e
			}
			if e.Kind == "closed" || e.Kind == "host" || e.Kind == "passphrase" {
				f.t.Fatalf("expected %s, got %+v", kind, e)
			}
		case <-end:
			f.t.Fatalf("timeout waiting for %s", kind)
		}
	}
}

func (f *fixture) open(id, pass string, trust bool) {
	f.t.Helper()
	if err := f.m.Open(id, f.p.ID, pass, 123, 29); err != nil {
		f.t.Fatal(err)
	}
	if trust {
		check := f.wait("host").Data.(HostCheck)
		if check.Fingerprint != f.server.Fingerprint || check.Previous != "" {
			f.t.Fatal(check)
		}
		if err := f.m.Answer(id, true); err != nil {
			f.t.Fatal(err)
		}
	}
	f.wait("ready")
}

func (f *fixture) readUntil(text string) string {
	f.t.Helper()
	var buf bytes.Buffer
	for !strings.Contains(buf.String(), text) {
		buf.Write(f.wait("output").Data.([]byte))
	}
	return buf.String()
}

func (f *fixture) transfer() Transfer {
	f.t.Helper()
	for {
		j := f.wait("transfer").Data.(Transfer)
		switch j.State {
		case "done", "failed", "cancelled":
			return j
		}
	}
}

func TestTerminalEncodingResizeAndReconnect(t *testing.T) {
	for _, codec := range []string{"utf-8", "gb18030"} {
		t.Run(codec, func(t *testing.T) {
			f := setup(t, false)
			f.server.GB.Store(codec == "gb18030")
			f.p.Encoding = codec
			if _, err := f.m.book.Save(profiles.Draft{Profile: f.p}); err != nil {
				t.Fatal(err)
			}
			f.open("tab1", f.server.Password, true)
			if text := f.readUntil("demo@localhost"); !strings.Contains(text, "本机集成测试") || strings.Contains(text, "�") {
				t.Fatal(text)
			}
			if err := f.m.Resize("tab1", 154, 32); err != nil {
				t.Fatal(err)
			}
			for _, size := range [][2]int{{123, 29}, {154, 32}} {
				select {
				case got := <-f.server.Sizes:
					if got != size {
						t.Fatal(got, size)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("no PTY size")
				}
			}
			msg := "测试中文、漢字、€ 和 🙂\r\n"
			if err := f.m.Input("tab1", msg); err != nil {
				t.Fatal(err)
			}
			f.readUntil(msg)
			f.server.Drop()
			f.wait("closed")
			f.open("reconnect", f.server.Password, false)
			f.m.Stop("reconnect")
			f.wait("closed")
			if f.m.Count() != 0 {
				t.Fatal("session not removed")
			}
		})
	}
}

func TestRejectChangedKeyAndStopDuringPrompt(t *testing.T) {
	f := setup(t, false)
	if err := f.m.book.Trust(f.p.Address(), "", "previous"); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"one", "two"} {
		if err := f.m.Open(id, f.p.ID, f.server.Password, 123, 30); err != nil {
			t.Fatal(err)
		}
		check := f.wait("host").Data.(HostCheck)
		if check.Previous != "previous" {
			t.Fatal(check)
		}
		if i == 0 {
			if err := f.m.Answer(id, false); err != nil {
				t.Fatal(err)
			}
		} else {
			f.m.Stop(id)
		}
		f.wait("closed")
		if f.m.book.Fingerprint(f.p.Address()) != "previous" {
			t.Fatal("untrusted key committed")
		}
	}
}

func TestPrivateKeyLoginAndSFTPFault(t *testing.T) {
	f := setup(t, true)
	f.server.DisableSFTP.Store(true)
	if err := f.m.Open("no-pass", f.p.ID, "", 100, 20); err != nil {
		t.Fatal(err)
	}
	f.wait("passphrase")
	f.open("key", "测试口令", true)
	if _, err := f.m.List("key", "/"); err == nil {
		t.Fatal("missing SFTP not detected")
	}
	if err := f.m.Input("key", "still works"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("still works")
}

type packetSink struct{ bytes.Buffer }

func (*packetSink) Close() error { return nil }

func TestDeleteWriterForbidsDirectoryRemoval(t *testing.T) {
	dst := &packetSink{}
	w := fileDeleteWriter{dst}
	// Even if a server denies REMOVE, the library's RMDIR fallback
	// must never reach the transport, including with a split frame.
	for _, packet := range [][]byte{{0, 0, 0, 10, 15, 0, 0, 0, 1, 0, 0, 0, 1, 'x'}, {0, 0, 0, 10, 13}, {}, {0, 0, 0, 1, 15}} {
		if n, err := w.Write(packet); err == nil || n != 0 || dst.Len() != 0 {
			t.Fatal("unexpected request sent")
		}
	}
}

func TestDeleteFile(t *testing.T) {
	f := setup(t, false)
	f.open("tab", f.server.Password, true)
	list := func() Listing {
		t.Helper()
		l, err := f.m.List("tab", "")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	l := list()
	var chosen, folder Entry
	for _, e := range l.Entries {
		if e.Name == "配置示例.yaml" {
			chosen = e
		}
		if e.Kind == "dir" {
			folder = e
		}
	}
	if chosen.Name == "" || folder.Name == "" {
		t.Fatal("missing test files")
	}
	refuse := func(dir string, e Entry) {
		t.Helper()
		if err := f.m.DeleteFile("tab", dir, e); err == nil {
			t.Fatal("unexpected deletion", e, dir)
		}
	}
	for _, name := range []string{"", ".", "..", "../readme.txt", "a/b", "a\\b", "x\x00", "x\nx", "x\u202ex"} {
		bad := chosen
		bad.Name = name
		refuse(l.Path, bad)
	}
	for _, dir := range []string{"", "relative", "/tmp/../home/demo", "/home/demo/", "/home/\ndemo"} {
		refuse(dir, chosen)
	}
	refuse(l.Path, folder)
	folder.Kind = "file" // Lstat must reject a forged file even for an empty directory.
	refuse(l.Path, folder)
	link := chosen
	link.Kind = "link"
	refuse(l.Path, link)
	stale := chosen
	stale.Size++
	refuse(l.Path, stale)
	stale = chosen
	stale.Modified--
	refuse(l.Path, stale)
	s := f.m.get("tab")
	target := l.Path + "/" + chosen.Name
	for range cap(f.m.slots) {
		f.m.slots <- struct{}{}
	}
	if err := f.m.Download("tab", target, filepath.Join(t.TempDir(), "queued")); err != nil {
		t.Fatal(err)
	}
	queued := f.wait("transfer").Data.(Transfer)
	refuse(l.Path, chosen)
	f.m.Cancel("tab", queued.ID)
	if end := f.transfer(); end.State != "cancelled" {
		t.Fatal(end)
	}
	for range cap(f.m.slots) {
		<-f.m.slots
	}
	release, err := s.reserveChange(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.Download("tab", target, filepath.Join(t.TempDir(), "test")); err == nil {
		t.Fatal("download during deletion")
	}
	release()
	if len(list().Entries) != len(l.Entries) {
		t.Fatal("changed a file during a rejected request")
	}
	if err := f.m.DeleteFile("tab", l.Path, chosen); err != nil {
		t.Fatal(err)
	}
	refuse(l.Path, chosen)
	after := list()
	if len(after.Entries) != len(l.Entries)-1 {
		t.Fatal(after)
	}
	for _, e := range after.Entries {
		if e.Name == chosen.Name {
			t.Fatal("wrong file removed")
		}
	}
}

func TestFilesAndMonitoring(t *testing.T) {
	f := setup(t, false)
	f.open("tab", f.server.Password, true)
	if _, err := f.m.Sample("tab"); err != nil {
		t.Fatal(err)
	}
	// Both loopback calls can fall on the same Windows clock tick.
	// Rate assertions below require a non-zero measurement window.
	time.Sleep(20 * time.Millisecond)
	stats, err := f.m.Sample("tab")
	if err != nil || stats.CPU != 25 || len(stats.Volumes) != 2 || stats.Memory != 8<<30 || stats.TX <= 0 ||
		!stats.DiskIO.Ready || stats.DiskIO.Read <= 0 || stats.DiskIO.Write <= 0 || stats.DiskIO.IOPS <= 0 {
		t.Fatal(err, stats)
	}
	l, err := f.m.List("tab", "")
	if err != nil || len(l.Entries) < 2 || l.Path != "/home/demo" {
		t.Fatal(err, l)
	}
	if e := f.m.Mkdir("tab", l.Path, "备份"); e != nil {
		t.Fatal(e)
	}
	if e := f.m.Mkdir("tab", l.Path, "../bad"); e == nil {
		t.Fatal("unexpected directory traversal")
	}
	dir := l.Path + "/备份"
	local := filepath.Join(t.TempDir(), "中文文件.bin")
	data := make([]byte, 2<<20+123)
	rand.Read(data)
	if err = os.WriteFile(local, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = f.m.Upload("tab", dir, local); err != nil {
		t.Fatal(err)
	}
	if j := f.transfer(); j.State != "done" || j.Total != int64(len(data)) {
		t.Fatal(j)
	}
	if err = f.m.Upload("tab", dir, local); err != nil {
		t.Fatal(err)
	}
	if j := f.transfer(); j.State != "failed" || !strings.Contains(j.Message, "已存在") {
		t.Fatal(j)
	}
	if err = f.m.Rename("tab", dir, filepath.Base(local), "新名字.bin"); err != nil {
		t.Fatal(err)
	}
	dest := local + ".download"
	if err = f.m.Download("tab", dir+"/新名字.bin", dest); err != nil {
		t.Fatal(err)
	}
	if j := f.transfer(); j.State != "done" {
		t.Fatal(j)
	}
	out, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(out, data) {
		t.Fatal("binary mismatch", err)
	}
	l, err = f.m.List("tab", dir)
	if err != nil || len(l.Entries) != 1 || l.Entries[0].Name != "新名字.bin" {
		t.Fatal(err, l)
	}
}

func TestMonitorMath(t *testing.T) {
	now := time.Now()
	st, prev, err := parseSample(testssh.Sample(1), now, nil)
	if err != nil || st.CPU != -1 {
		t.Fatal(st, err)
	}
	st, _, err = parseSample(testssh.Sample(2), now, prev)
	if err != nil || st.RX != 0 || st.TX != 0 {
		t.Fatal("same-tick sample must not divide by zero", st, err)
	}
	st, _, err = parseSample(testssh.Sample(2), now.Add(2*time.Second), prev)
	if err != nil || st.CPU != 25 || st.RX != 524288 || st.TX != 131072 {
		t.Fatal(st, err)
	}
	if _, _, e := parseSample("not Linux", now, nil); e == nil {
		t.Fatal("bad monitor data accepted")
	}
}

func TestCancelQueuedTransfer(t *testing.T) {
	f := setup(t, false)
	f.open("busy", f.server.Password, true)
	for range cap(f.m.slots) {
		f.m.slots <- struct{}{}
	}
	dest := filepath.Join(t.TempDir(), "untouched.txt")
	if e := f.m.Download("busy", "/home/demo/readme.txt", dest); e != nil {
		t.Fatal(e)
	}
	j := f.wait("transfer").Data.(Transfer)
	f.m.Cancel("busy", j.ID)
	if j = f.transfer(); j.State != "cancelled" {
		t.Fatal(j)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("created cancelled file")
	}
}
