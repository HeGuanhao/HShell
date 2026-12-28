package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/update"
	"golang.org/x/crypto/ssh"
)

func testPrivateKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clear(key) })
	return key
}

func readTestFile(t *testing.T, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEncryptedBackup(t *testing.T) {
	key := testPrivateKey(t)
	pass := []byte("test-only phrase for moving a throwaway key")
	file := filepath.Join(t.TempDir(), "发布 密钥.hshellkey")
	if err := exportKey(file, key, pass); err != nil {
		t.Fatal(err)
	}
	data := readTestFile(t, file)
	var encrypted *ssh.PassphraseMissingError
	if _, err := ssh.ParseRawPrivateKey(data); !errors.As(err, &encrypted) {
		t.Fatal("backup is not an encrypted OpenSSH key")
	}
	if bytes.Contains(data, pass) || bytes.Contains(data, key.Seed()) || bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString(key.Seed()))) {
		t.Fatal("exposed private material")
	}
	restored, err := decodeBackup(data, pass)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(restored)
	if !restored.Equal(key) || checkPublisher(restored) == nil {
		t.Fatal("backup did not round trip or a foreign publisher was trusted")
	}
	if err := exportKey(file, testPrivateKey(t), pass); !errors.Is(err, os.ErrExist) || !bytes.Equal(data, readTestFile(t, file)) {
		t.Fatal("an existing backup could be replaced")
	}
	plain, err := ssh.MarshalPrivateKey(key, "test only")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ data, pass []byte }{
		{data, nil}, {data, []byte("not the passphrase")}, {data[:len(data)/2], pass},
		{pem.EncodeToMemory(plain), pass}, {[]byte("bad backup"), pass},
	} {
		if _, err := decodeBackup(tc.data, tc.pass); err == nil {
			t.Fatal("accepted an invalid or unprotected backup")
		}
	}
}

func TestBackupInputs(t *testing.T) {
	for _, pass := range []string{"", "   ", "too short", "contains\nmore lines", "contains\x00null bytes", strings.Repeat("a", maxPassphrase+1)} {
		if validatePassphrase([]byte(pass), true) == nil {
			t.Fatal("accepted malformed export passphrase")
		}
	}
	if validatePassphrase([]byte("一个仅用于测试的很长很长的密钥备份口令"), true) != nil {
		t.Fatal("rejected Unicode")
	}
	file := filepath.Join(t.TempDir(), "x.hshellkey")
	key := testPrivateKey(t)
	if exportKey(file, key, []byte("short")) == nil || exportKey(file+".txt", key, []byte("long test phrase for wrong suffix")) == nil {
		t.Fatal("unsafe export accepted")
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed export left a file")
	}
}

func withPassphrase(t *testing.T, pass []byte) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		r.Close()
	})
	if _, err := w.Write(append(bytes.Clone(pass), '\r', '\n')); err != nil {
		t.Fatal(err)
	}
	w.Close()
}

func TestPortableKeyRejectsForeignPublisher(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")
	pass := []byte("another test only passphrase")
	path := filepath.Join(dir, "other.hshellkey")
	if err := exportKey(path, testPrivateKey(t), pass); err != nil {
		t.Fatal(err)
	}
	withPassphrase(t, pass)
	err := run([]string{"-key", path, "-passphrase-stdin", "-dir", dir, "-version", update.History()[0].Version})
	if err == nil || !strings.Contains(err.Error(), "公钥不匹配") || strings.Contains(err.Error(), string(pass)) {
		t.Fatal("wrong publisher must fail without local key access or passphrase disclosure")
	}
	for _, name := range []string{update.ManifestFile, "msi-marker.txt", "SHA256SUMS.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected release output")
		}
	}
}

func TestPassphrasePipe(t *testing.T) {
	for _, test := range []struct {
		name string
		pass string
		ok   bool
	}{
		{"preserve spaces", "  words and spaces   ", true},
		{"utf8", "一次性测试发布口令", true},
		{"blank", "  ", false},
		{"multiple lines", "first\nsecond", false},
		{"over limit", strings.Repeat("a", maxPassphrase+1), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			withPassphrase(t, []byte(test.pass))
			pass, err := readPassphrase(true, false)
			defer clear(pass)
			if (err == nil) != test.ok || test.ok && string(pass) != test.pass {
				t.Fatal("unexpected passphrase handling")
			}
		})
	}
}

func TestConflictingModes(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_CACHE_HOME", tmp)
	t.Setenv("HOME", tmp)
	for _, args := range [][]string{
		{"-init", "-import-key", "private.hshellkey"},
		{"-export-key", "a.hshellkey", "-import-key", "b.hshellkey"},
		{"-key", "a.hshellkey", "-export-key", "b.hshellkey"},
		{"-key=", "-version", update.History()[0].Version},
		{"-passphrase-stdin"}, {"-import-key", "a.hshellkey", "-version", "1.0.0"},
	} {
		if run(args) == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Fatal("invalid flags changed the local store")
	}
}
