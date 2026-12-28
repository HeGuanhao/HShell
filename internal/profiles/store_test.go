package profiles

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func draft() Draft {
	return Draft{Profile: Profile{Host: "10.1.1.1", User: "admin", Auth: "password", Encoding: "utf-8", Port: 22}}
}

func newBook(t *testing.T) *Store {
	t.Helper()
	b, err := Load(filepath.Join(t.TempDir(), "nested", "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBookRestartEditDelete(t *testing.T) {
	b := newBook(t)
	in := draft()
	in.Profile.Host = " [::1] "
	p, err := b.Save(in)
	if err != nil || p.Address() != "[::1]:22" || p.ID == "" {
		t.Fatal(p, err)
	}
	if err = b.Touch(p); err != nil {
		t.Fatal(err)
	}
	b, err = Load(b.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.List()) != 1 || b.List()[0].LastUsed == 0 {
		t.Fatal(b.List())
	}
	p.Name = "生产机 · 深圳"
	if p, err = b.Save(Draft{Profile: p}); err != nil || p.LastUsed == 0 {
		t.Fatal(p, err)
	}
	q, s, e := b.Resolve(p.ID, "once")
	if e != nil || q.Name != p.Name || s != "once" {
		t.Fatal(q, e)
	}
	if err = b.Delete(p.ID); err != nil {
		t.Fatal(err)
	}
	b, err = Load(b.path)
	if err != nil || len(b.List()) != 0 {
		t.Fatal(err)
	}
	if _, e := b.Save(Draft{Profile: p}); e == nil {
		t.Fatal("stale edit resurrected record")
	}
}

func TestProtectedLogin(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("requires a supported configuration backend")
	}
	b := newBook(t)
	in := draft()
	in.Secret = "Go-test-测试-DO-NOT-STORE"
	in.Remember = true
	p, err := b.Save(in)
	if err != nil || !p.Remembered {
		t.Fatal(p, err)
	}
	raw, err := os.ReadFile(b.path)
	if err != nil || bytes.Contains(raw, []byte(in.Secret)) {
		t.Fatal("plaintext persisted", err)
	}
	b, err = Load(b.path)
	if err != nil {
		t.Fatal(err)
	}
	p.Name = "rename"
	in2 := Draft{Profile: p, Remember: true}
	if _, e := b.Save(in2); e != nil {
		t.Fatal(e)
	}
	_, secret, err := b.Resolve(p.ID, "")
	if err != nil || secret != in.Secret {
		t.Fatal("roundtrip failed", err)
	}
	in2.Profile.Host = "other.example.org"
	if _, e := b.Save(in2); e == nil {
		t.Fatal("password silently carried to changed endpoint")
	}
	in2.Remember = false
	q, e := b.Save(in2)
	if e != nil || q.Remembered {
		t.Fatal(q, e)
	}
	if _, _, e = b.Resolve(q.ID, ""); e == nil {
		t.Fatal("secret still present")
	}
}

func TestTrustAndWriteFailure(t *testing.T) {
	b := newBook(t)
	if err := b.Trust("a:22", "", "one"); err != nil {
		t.Fatal(err)
	}
	if err := b.Trust("a:22", "", "two"); err == nil {
		t.Fatal("unexpected key accepted")
	}
	loaded, e := Load(b.path)
	if e != nil || loaded.Fingerprint("a:22") != "one" {
		t.Fatal(e)
	}
	orig := b.path
	b.path = filepath.Join(orig, "no-such-dir")
	if _, e := b.Save(draft()); e == nil || len(b.List()) != 0 {
		t.Fatal("failure not atomic")
	}
	if e := b.Trust("a:22", "one", "three"); e == nil || b.Fingerprint("a:22") != "one" {
		t.Fatal("failure changed fingerprint")
	}
	if err := os.WriteFile(orig, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(orig); err == nil {
		t.Fatal("corruption not detected")
	}
}

func TestValidation(t *testing.T) {
	b := newBook(t)
	for _, host := range []string{"", "ssh://host", "a@host", "hi there", "ip:22", "a\nb", "host\000", "[foo]bar", strings.Repeat("f", 256)} {
		in := draft()
		in.Profile.Host = host
		if _, e := b.Save(in); e == nil {
			t.Errorf("%q accepted", host)
		}
	}
	for _, port := range []int{-1, 0, 65536} {
		in := draft()
		in.Profile.Port = port
		if _, e := b.Save(in); e == nil {
			t.Fatalf("accepted port %d", port)
		}
	}
}
