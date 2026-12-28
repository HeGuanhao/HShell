package profiles

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "hshell-test-key-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(root)
	if err := os.Setenv("XDG_DATA_HOME", root); err != nil {
		panic(err)
	}
	m.Run()
}

func TestLinuxConfigurationKey(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	key := filepath.Join(root, "hshell", "profile.key")
	secret := []byte("HShell fixture")
	first, err := protect(secret)
	if err != nil {
		t.Fatal(err)
	}
	second, err := protect(secret)
	if err != nil || bytes.Equal(first, second) || bytes.Contains(first, secret) {
		t.Fatal("invalid protected data", err)
	}
	if plain, err := unprotect(first); err != nil || !bytes.Equal(plain, secret) {
		t.Fatal("round trip", err)
	}
	first[0] ^= 1
	if _, err := unprotect(first); err == nil {
		t.Fatal("accepted modified data")
	}
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := protect(secret); err == nil {
		t.Fatal("accepted public key file")
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if _, err := unprotect(second); err == nil {
		t.Fatal("missing key")
	}
	if _, err := os.Stat(key); !os.IsNotExist(err) {
		t.Fatal("replaced missing key")
	}
	if err := os.Symlink(filepath.Join(root, "missing"), key); err != nil {
		t.Fatal(err)
	}
	if _, err := protect(secret); err == nil {
		t.Fatal("followed symlink")
	}
}
