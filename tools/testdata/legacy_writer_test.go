package profiles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Compiled with each unmodified historical profile package, including its
// original Windows credentials implementation. All values are synthetic.
func TestWriteLegacyBook(t *testing.T) {
	dir := os.Getenv("HSHELL_LEGACY_OUTPUT")
	if dir == "" {
		t.Fatal("missing isolated output directory")
	}
	book, err := Load(filepath.Join(dir, "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := book.Save(Draft{Profile: Profile{Name: "旧版 · 服务器", Group: "研发", Host: "example.invalid", Port: 2222, User: "fixture", Auth: "password", Encoding: "gb18030", StartDir: "/srv/fixture"}, Secret: "fixture-only-password", Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := book.Touch(p); err != nil {
		t.Fatal(err)
	}
	if err := book.Trust(p.Address(), "", "SHA256:fixture-pin"); err != nil {
		t.Fatal(err)
	}
	// Pre-1.3 Profile structs ignore the jumpID field.
	var other Profile
	if err := json.Unmarshal([]byte("{\"jumpID\":\""+p.ID+"\"}"), &other); err != nil {
		t.Fatal(err)
	}
	other.Host, other.Port, other.Name, other.User = "internal.invalid", 22, "密钥登录", "other"
	other.Auth, other.Encoding, other.KeyPath = "key", "utf-8", filepath.Join(dir, "external.key")
	if _, err := book.Save(Draft{Profile: other}); err != nil {
		t.Fatal(err)
	}
	prefs := map[string]any{"Font": 18, "Theme": 2, "Interval": 10, "Scrollback": 2000, "Left": 260, "Bottom": 240}
	switch filepath.Base(dir) {
	case "1.4.0":
		prefs["IdleMinutes"] = 0
	case "1.4.1":
		prefs["IdleMinutes"] = 60
	case "1.4.2":
		prefs["IdleMinutes"] = 30
	}
	if err := fixtureConfig(filepath.Join(dir, "settings.json"), prefs); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("HSHELL_LEGACY_WORKSPACE") == "1" {
		lib := map[string]any{"Version": 1, "Commands": []any{map[string]string{"Name": "目录", "Body": "pwd"}}, "Spaces": []any{map[string]any{"Name": "全部", "Profiles": []string{p.ID}}}}
		if err := fixtureConfig(filepath.Join(dir, "workspace.json"), lib); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "unrelated.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Log("saved two profiles, user-bound password, host pin and preferences")
}
