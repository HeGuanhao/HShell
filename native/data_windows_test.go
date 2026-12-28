package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/lxn/win"
)

func dataFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		files[name] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func neverAsk(t *testing.T) func(string, string) int32 {
	return func(string, string) int32 { t.Fatal("unexpected legacy import prompt"); return win.IDCANCEL }
}
func acceptImport(string, string) int32 { return win.IDYES }

func TestLegacyReleases(t *testing.T) {
	cases := os.Getenv("HSHELL_LEGACY_CASES")
	if cases == "" {
		t.Skip("run tools/check-upgrade.ps1 with the original profile writers")
	}
	for _, version := range []string{"1.0.0", "1.1.0", "1.1.1", "1.2.0", "1.2.1", "1.3.0", "1.3.1", "1.3.2", "1.4.0", "1.4.1", "1.4.2"} {
		t.Run(version, func(t *testing.T) {
			src := filepath.Join(cases, version)
			prev := dataFiles(t, src)
			dest := t.TempDir()
			root, err := prepareData(dest, src, acceptImport)
			if err != nil {
				t.Fatal(err)
			}
			if root != filepath.Join(dest, "data") {
				t.Fatal("incorrect root", root)
			}
			a, err := newDesktop(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(a.profiles) != 2 {
				t.Fatal("lost profiles")
			}
			p, k := a.profiles[0], a.profiles[1]
			_, secret, err := a.book.Resolve(p.ID, "")
			if err != nil || secret != "fixture-only-password" || !p.Remembered || p.LastUsed == 0 || p.Group != "研发" || p.Name != "旧版 · 服务器" || p.StartDir != "/srv/fixture" || p.User != "fixture" || p.Encoding != "gb18030" || p.Address() != "example.invalid:2222" || a.book.Fingerprint(p.Address()) != "SHA256:fixture-pin" {
				t.Fatal("legacy profile, password, pin or metadata mismatch", err)
			}
			if k.Auth != "key" || k.KeyPath != filepath.Join(src, "external.key") {
				t.Fatal("external key reference changed")
			}
			if a.prefsError != nil || a.prefs.Font != 18 || a.prefs.Scrollback != 2000 || a.prefs.Interval != 10 {
				t.Fatal("lost preferences", a.prefsError)
			}
			idle := 30
			switch version {
			case "1.4.0":
				idle = 0
			case "1.4.1":
				idle = 60
			}
			if a.prefs.IdleMinutes != idle || a.prefs.adaptiveMonitor() {
				t.Fatal("changed legacy idle setting or custom monitoring interval")
			}
			if strings.HasPrefix(version, "1.3.") || strings.HasPrefix(version, "1.4.") {
				lib, err := a.readLibrary()
				if err != nil || len(lib.Spaces) != 1 || len(lib.Commands) != 1 || lib.Commands[0].Body != "pwd" || len(lib.Spaces[0].Profiles) != 1 || lib.Spaces[0].Profiles[0] != p.ID || k.JumpID != p.ID {
					t.Fatal("jump host or workspace lost", err)
				}
			}
			after := dataFiles(t, root)
			if after[dataMarker] != markerContents || after["unrelated.txt"] != "" {
				t.Fatal("wrong ownership marker or unrelated file imported")
			}
			for name, s := range after {
				if name == dataMarker {
					continue
				}
				if !strings.Contains(s, "\"protected\"") || strings.Contains(s, "example.invalid") || strings.Contains(s, "fixture-only-password") {
					t.Fatal("missing protection", name)
				}
			}
			if err := a.book.Delete(k.ID); err != nil {
				t.Fatal(err)
			}
			if err := a.book.Delete(p.ID); err != nil {
				t.Fatal(err)
			}
			if got, err := prepareData(dest, src, neverAsk(t)); err != nil || got != root {
				t.Fatal("second launch", err)
			}
			if b, err := profiles.Load(filepath.Join(root, "connections.json")); err != nil || len(b.List()) != 0 {
				t.Fatal("old data resurrected", err)
			}
			if !reflect.DeepEqual(dataFiles(t, src), prev) {
				t.Fatal("backup modified")
			}
		})
	}
}

func TestFirstLaunchConsentAndIsolation(t *testing.T) {
	old := t.TempDir()
	file := filepath.Join(old, "connections.json")
	legacy := []byte("{\"version\":1,\"profiles\":[],\"hosts\":{}}")
	if err := os.WriteFile(file, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	for _, choice := range []int32{win.IDCANCEL, 0, win.IDNO, win.IDYES} {
		install := t.TempDir()
		asked := 0
		root, err := prepareData(install, old, func(from, to string) int32 {
			if from != old || to != filepath.Join(install, "data") {
				t.Fatal("incorrect prompt paths")
			}
			asked++
			return choice
		})
		if asked != 1 {
			t.Fatal("first launch must ask once")
		}
		if choice == win.IDCANCEL || choice == 0 {
			if !errors.Is(err, errImportCancelled) || len(dataFiles(t, install)) != 0 {
				t.Fatal("cancel should not initialize", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		got := dataFiles(t, root)
		if (got["connections.json"] != "") != (choice == win.IDYES) || got[dataMarker] != markerContents {
			t.Fatal("ignored first launch choice")
		}
		a, err := newDesktop(root)
		if err != nil {
			t.Fatal(err)
		}
		a.prefs.Interval = 30
		a.savePrefs()
		if _, err := a.book.Save(profiles.Draft{Profile: profiles.Profile{Name: "new", Host: "new.invalid", Port: 22, User: "test", Auth: "password", Encoding: "utf-8"}}); err != nil {
			t.Fatal(err)
		}
		got = dataFiles(t, install)
		if len(got) != 3 || got[filepath.Join("data", "settings.json")] == "" || got[filepath.Join("data", "connections.json")] == "" {
			t.Fatal("data outside expected locations")
		}
		if _, err := prepareData(install, old, neverAsk(t)); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, legacy) || len(dataFiles(t, old)) != 1 {
			t.Fatal("old data modified")
		}
	}
}

func TestCorruptImportAndReinstall(t *testing.T) {
	old, install := t.TempDir(), t.TempDir()
	file := filepath.Join(old, "connections.json")
	bad := []byte("{\"version\":1,\"profiles\":[],\"hosts\":null}")
	if err := os.WriteFile(file, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareData(install, old, acceptImport); err == nil {
		t.Fatal("invalid book imported")
	}
	if entries, err := os.ReadDir(install); err != nil || len(entries) != 0 {
		t.Fatal("partial import left behind")
	}
	if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, bad) {
		t.Fatal("source corrupted")
	}
	if err := os.WriteFile(file, []byte("{\"version\":1,\"profiles\":[],\"hosts\":{}}"), 0600); err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(install, "data", "logs")
	if err := os.MkdirAll(logs, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, "mine.txt"), []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := profiles.WriteConfig(filepath.Join(old, "logs", "terminal-00.json"), map[string]string{"Text": "fixture-log"}); err != nil {
		t.Fatal(err)
	}
	root, err := prepareData(install, old, acceptImport)
	if err != nil {
		t.Fatal(err)
	}
	got := dataFiles(t, root)
	if got[filepath.Join("logs", "mine.txt")] != "untouched" || got[filepath.Join("logs", "terminal-00.json")] == "" || got[dataMarker] != markerContents {
		t.Fatal("reinstall beside unrelated data")
	}
}

func TestNoImplicitLegacyFallback(t *testing.T) {
	old, install := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(old, "other.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareData(install, old, neverAsk(t)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(install, "data", dataMarker), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareData(install, old, neverAsk(t)); err == nil {
		t.Fatal("unverified directory accepted")
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "data"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareData(other, old, neverAsk(t)); err == nil {
		t.Fatal("non-directory accepted")
	}
	if len(dataFiles(t, old)) != 1 {
		t.Fatal("wrote outside install path")
	}
}

func TestUnmarkedFilesNeverAdopted(t *testing.T) {
	for _, name := range []string{"connections.json", "Workspace.JSON", "logs/terminal-47.json",
		"crashes/crash-20261228-152600-0000000123.log", "crashes/crash-20261228-152601-0000000124.tmp",
		"transfers/ABCDEFGHIJKLMNOPQRSTUVWXYZ.json", "updates/hshell-ABCDEFGHIJKLMNOPQRSTUVWXYZ.msi",
		"updates/hshell-ABCDEFGHIJKLMNOPQRSTUVWXYZ.msi.json", ".hshell-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp"} {
		install := t.TempDir()
		path := filepath.Join(install, "data", name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("personal"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := prepareData(install, "", neverAsk(t)); err == nil {
			t.Fatalf("claimed %s", name)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "personal" || len(dataFiles(t, install)) != 1 {
			t.Fatal(name, err)
		}
	}
}
