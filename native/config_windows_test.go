package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivatePreferences(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "settings.json")
	p := defaultPrefs()
	p.Theme, p.Interval, p.Font = 1, 10, 17
	original, _ := json.Marshal(p)
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := readPrefs(root)
		if err != nil || got != p {
			t.Fatal("preferences lost after migration", err)
		}
	}
	a, err := newDesktop(root)
	if err != nil {
		t.Fatal(err)
	}
	a.prefs.Font = 13
	a.savePrefs()
	saved, err := os.ReadFile(file)
	if err != nil || bytes.Contains(saved, []byte("Scrollback")) || bytes.Contains(saved, []byte("Font")) {
		t.Fatal("plain settings found")
	}
	if got, e := readPrefs(root); e != nil || got.Font != 13 {
		t.Fatal("settings lost", e)
	}
	if err = os.WriteFile(file, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := newDesktop(root)
	if err != nil || b.prefs != defaultPrefs() || b.prefsError == nil {
		t.Fatal("settings recovery failed", err)
	}
	b.prefs.Font = 20
	b.savePrefs()
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "broken" {
		t.Fatal("broken file overwritten")
	}
}
