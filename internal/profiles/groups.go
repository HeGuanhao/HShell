package profiles

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/HeGuanhao/HShell/internal/diag"
)

var errGroupMissing = diag.New(diag.Profile, "分组已不存在，请重新选择")

func validGroupName(name string) bool {
	return name != "" && len(name) <= 4096 && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Older books and OpenSSH imports store names on the profiles only. Keep
// those names verbatim, including case variants, and retain empty groups.
func (d *disk) collectGroups() error {
	names := make(map[string]bool, len(d.Groups))
	for _, name := range d.Groups {
		name = strings.TrimSpace(name)
		if !validGroupName(name) {
			return diag.New(diag.Profile, "分组名称无效")
		}
		names[name] = true
	}
	for _, p := range d.Profiles {
		if p.Group != "" {
			names[p.Group] = true
		}
	}
	d.Groups = make([]string, 0, len(names))
	for name := range names {
		d.Groups = append(d.Groups, name)
	}
	slices.Sort(d.Groups)
	return nil
}

func (s *Store) Groups() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.data.Groups...)
}

// SaveGroup creates a group (original == "") or replaces the membership
// of one existing group. Unchecked rows in other groups are never changed.
func (s *Store) SaveGroup(original, name string, members []string) error {
	name = strings.TrimSpace(name)
	if !validGroupName(name) {
		return diag.New(diag.Profile, "请填写有效的分组名称，不能包含控制字符或超过 4096 字节")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data
	i := slices.Index(d.Groups, original)
	if original != "" && i < 0 {
		return errGroupMissing
	}
	if name != original {
		if name == "全部连接" || name == "未分组" {
			return diag.New(diag.Profile, "该名称用于系统分类，请换一个分组名称")
		}
		for _, other := range d.Groups {
			if other != original && strings.EqualFold(other, name) {
				return diag.New(diag.Profile, "同名分组已存在，请换一个名称")
			}
		}
	}
	d.Groups = slices.Clone(d.Groups)
	if i < 0 {
		d.Groups = append(d.Groups, name)
	} else {
		d.Groups[i] = name
	}
	slices.Sort(d.Groups)
	return s.commitMembers(d, members, original, name)
}

func (s *Store) DeleteGroup(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data
	i := slices.Index(d.Groups, name)
	if i < 0 {
		return errGroupMissing
	}
	d.Groups = slices.Delete(slices.Clone(d.Groups), i, i+1)
	return s.commitMembers(d, nil, name, "")
}

// MoveToGroup changes only the specified rows. An empty name unassigns them.
func (s *Store) MoveToGroup(ids []string, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name != "" && !slices.Contains(s.data.Groups, name) {
		return errGroupMissing
	}
	if len(ids) == 0 {
		return nil
	}
	return s.commitMembers(s.data, ids, "", name)
}

// Caller holds s.mu. One encrypted write covers the group and every row.
// Never resolve or re-save credentials to change a group.
func (s *Store) commitMembers(d disk, ids []string, original, name string) error {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	d.Profiles = slices.Clone(d.Profiles)
	for i := range d.Profiles {
		p := &d.Profiles[i]
		if want[p.ID] {
			p.Group = name
			delete(want, p.ID)
		} else if original != "" && p.Group == original {
			p.Group = ""
		}
	}
	if len(want) != 0 {
		return ErrMissing
	}
	return s.commit(d)
}
