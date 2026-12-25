package profiles

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyMigrationAndIntegrity(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "connections.json")
	const secret = "demo-passphrase-仅测试"
	pw, err := protect([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	p := draft().Profile
	p.Name, p.Group, p.ID, p.User, p.StartDir, p.Host, p.LastUsed = "演示会话", "开发服务", "test-connection-id", "test-account", "/home/demo", "demo.example.invalid", 123
	const fp = "SHA256:test-fingerprint"
	d := disk{Version: 1, Profiles: []saved{{Profile: p, Protected: pw}}, Hosts: map[string]string{p.Address(): fp}}
	legacy, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := Load(file)
		if err != nil {
			t.Fatal(err)
		}
		got, pass, err := s.Resolve(p.ID, "")
		if err != nil || pass != secret || got.Host != p.Host || got.LastUsed != p.LastUsed || s.Fingerprint(p.Address()) != fp {
			t.Fatal("lost credentials, address, pin or recent timestamp after migration")
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{p.Host, p.User, p.Name, p.StartDir, p.Group, p.ID, fp, secret, "profiles", "keyPath", "remembered", "lastUsed"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatal("plaintext in saved configuration")
		}
	}
	var env envelope
	if json.Unmarshal(raw, &env) != nil || env.Version != 2 || len(env.Protected) < 32 {
		t.Fatal("unrecognized encrypted record")
	}
	wrong := filepath.Join(dir, "settings.json")
	if err = os.WriteFile(wrong, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadConfig(wrong, &d); err == nil {
		t.Fatal("accepted a different type of encrypted document")
	}
	env.Protected[len(env.Protected)/2] ^= 1
	damaged, _ := json.Marshal(env)
	for _, bad := range [][]byte{damaged, {}, []byte("{}"), []byte(`{"version":2,"protected":""}`), []byte(`{"version":1,"hosts":{},"profiles":[{}]}`)} {
		if err = os.WriteFile(file, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = Load(file); err == nil {
			t.Fatal("damaged or incomplete file accepted")
		}
		still, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(still, bad) {
			t.Fatal("failed read replaced its input")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("unexpected migration backups or temporary files")
	}
}

func TestMigrationReadOnlyFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "connections.json")
	legacy := []byte(`{"version":1,"profiles":[],"hosts":{}}`)
	if err := os.WriteFile(file, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(file, 0600)
	if _, err := Load(file); err == nil {
		t.Fatal("migration should refuse to overwrite a read-only file")
	}
	raw, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(raw, legacy) {
		t.Fatal("failed migration lost original file")
	}
}
