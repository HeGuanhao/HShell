package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestImportPreservesLocalKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "新电脑", "msi-release-key.dpapi")
	key := testPrivateKey(t)
	if err := installKey(file, key); err != nil {
		t.Fatal(err)
	}
	before := readTestFile(t, file)
	if bytes.Contains(before, key.Seed()) {
		t.Fatal("stored plaintext")
	}
	local, err := readLocal(file)
	defer clear(local)
	if err != nil || !local.Equal(key) {
		t.Fatal("could not use installed key")
	}
	if err := installKey(file, key); err != nil {
		t.Fatal("repeated import", err)
	}
	if installKey(file, testPrivateKey(t)) == nil || !bytes.Equal(before, readTestFile(t, file)) {
		t.Fatal("changed existing key")
	}
	damaged := []byte("unreadable")
	if err := os.WriteFile(file, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	if installKey(file, key) == nil || !bytes.Equal(damaged, readTestFile(t, file)) {
		t.Fatal("overwrote unreadable key")
	}
	if entries, err := os.ReadDir(filepath.Dir(file)); err != nil || len(entries) != 1 {
		t.Fatal("left staging files behind")
	}
}

func TestPublisherInitialisationAndForeignImport(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	file, err := localKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := readLocal(file)
	if _, err := os.Stat(file); readErr == nil || !os.IsNotExist(err) {
		t.Fatal("missing key should require explicit setup")
	}
	if err := run([]string{"-init"}); err != nil {
		t.Fatal(err)
	}
	before := readTestFile(t, file)
	if err := run([]string{"-init"}); err != nil || !bytes.Equal(before, readTestFile(t, file)) {
		t.Fatal("repeat initialization overwrote the local key")
	}
	foreign := filepath.Join(t.TempDir(), "different.hshellkey")
	pass := []byte("temporary test phrase for import")
	if err := exportKey(foreign, testPrivateKey(t), pass); err != nil {
		t.Fatal(err)
	}
	withPassphrase(t, pass)
	if run([]string{"-import-key", foreign, "-passphrase-stdin"}) == nil || !bytes.Equal(before, readTestFile(t, file)) {
		t.Fatal("foreign import changed the configured local key")
	}
}
