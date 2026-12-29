package profiles

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestConnectionGroups(t *testing.T) {
	s := newBook(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	reload := func() {
		t.Helper()
		var err error
		s, err = Load(s.path)
		must(err)
	}
	must(s.SaveGroup("", "  开发环境  ", nil))
	must(s.SaveGroup("", "QA", nil))
	reload()
	names := s.Groups()
	if !slices.Equal(names, []string{"QA", "开发环境"}) {
		t.Fatal("empty groups lost", names)
	}
	names[0] = "overwritten"
	for _, bad := range []string{"", "  ", "未分组", "全部连接", "qa ", "开发环境", "a\nb", strings.Repeat("a", 4097)} {
		if s.SaveGroup("", bad, nil) == nil {
			t.Fatalf("invalid or duplicate name accepted: %.16q", bad)
		}
	}
	in := draft()
	in.Profile.Group = "missing"
	if _, err := s.Save(in); err == nil {
		t.Fatal("connection editor implicitly created a group")
	}
	in.Profile.Group = ""
	in.Remember, in.Secret = true, "fixture-only"
	hop, err := s.Save(in)
	must(err)
	in.Profile.Group, in.Profile.Host, in.Profile.JumpID = "QA", "example.invalid", hop.ID
	target, err := s.Save(in)
	must(err)
	extra, err := s.Save(draft())
	must(err)
	must(s.Trust(hop.Address(), "", "fixture-pin"))
	s.RecordUse(target, nil)
	before := slices.Clone(s.data.Profiles)
	check := func(want ...string) {
		t.Helper()
		if len(want) != len(s.data.Profiles) || s.Fingerprint(hop.Address()) != "fixture-pin" {
			t.Fatal("connections or pins lost")
		}
		for i, row := range s.data.Profiles {
			expected := before[i]
			expected.Group = want[i]
			if !reflect.DeepEqual(row, expected) {
				t.Fatalf("unexpected changes in row %d, group = %q", i, row.Group)
			}
		}
	}
	must(s.MoveToGroup([]string{target.ID, hop.ID}, "开发环境"))
	reload()
	check("开发环境", "开发环境", "")
	must(s.SaveGroup("开发环境", "生产 & 运维", []string{target.ID, extra.ID}))
	must(s.SaveGroup("QA", "QA", []string{hop.ID}))
	check("QA", "生产 & 运维", "生产 & 运维")
	must(s.MoveToGroup([]string{extra.ID}, ""))
	check("QA", "生产 & 运维", "")
	raw, err := os.ReadFile(s.path)
	must(err)
	if bytes.Contains(raw, []byte("生产 & 运维")) {
		t.Fatal("plaintext group in encrypted book")
	}
	must(s.DeleteGroup("生产 & 运维"))
	reload()
	check("QA", "", "")
	if p, secret, err := s.Resolve(target.ID, ""); err != nil || secret != in.Secret || p.LastUsed == 0 || p.JumpID != hop.ID {
		t.Fatal("credential, time or jump reference lost", err)
	}
	if !slices.Equal(s.Groups(), []string{"QA"}) {
		t.Fatal(s.Groups())
	}
}

func TestGroupRollbackAndLegacy(t *testing.T) {
	s := newBook(t)
	p := draft().Profile
	p.ID, p.Group = "old", "旧标签"
	d := disk{Version: 1, Profiles: []saved{{Profile: p}}, Hosts: map[string]string{}}
	if err := WriteConfig(s.path, d); err != nil {
		t.Fatal(err)
	}
	s, err := Load(s.path)
	if err != nil || !slices.Equal(s.Groups(), []string{"旧标签"}) {
		t.Fatal("legacy groups", err)
	}
	original := s.List()
	if len(original) != 1 || original[0].Group != p.Group || original[0].ID != p.ID {
		t.Fatal("legacy membership lost")
	}
	path := s.path
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{p.ID, "missing"}
	for _, err := range []error{
		s.SaveGroup("", "新建组", ids),
		s.SaveGroup("旧标签", "改名", ids),
		s.SaveGroup("gone", "新组", nil),
		s.MoveToGroup(ids, ""),
		s.MoveToGroup([]string{p.ID}, "gone"),
		s.DeleteGroup(""),
	} {
		if err == nil {
			t.Fatal("invalid group operation committed")
		}
	}
	s.path = filepath.Join(path, "unwritable")
	if s.SaveGroup("旧标签", "改名", nil) == nil || s.DeleteGroup("旧标签") == nil ||
		s.MoveToGroup([]string{p.ID}, "") == nil || s.SaveGroup("", "新组", nil) == nil {
		t.Fatal("write failure ignored")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || !slices.Equal(s.Groups(), []string{p.Group}) || !slices.Equal(s.List(), original) {
		t.Fatal("failed operation changed the store or file", err)
	}
	s.path = path
	if err := s.Delete(p.ID); err != nil {
		t.Fatal(err)
	}
	s, err = Load(path)
	if err != nil || !slices.Equal(s.Groups(), []string{p.Group}) {
		t.Fatal("legacy group lost after removing its last connection", err)
	}
}
