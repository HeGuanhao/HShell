package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/remote"
)

// A group is tied to the visible row order. Filtering, sorting or replacing
// the listing invalidates all row indices. It never has a single-file target.
func (f *fileView) resetGroup() {
	f.multi, f.anchor, f.cursor = nil, 0, 0
}
func (f *fileView) clearPicked() {
	f.resetGroup()
	f.selected, f.selectedIndex = "", -1
}
func (a *desktop) selectFileRow(row int, ctrl, shift bool) {
	f := &a.files
	if f.loading || f.filtering || row < 0 || row >= len(f.shown) {
		return
	}
	if !ctrl && !shift {
		f.clearPicked()
		f.anchor, f.cursor = row+1, row+1
		f.selectedIndex = f.shown[row]
		f.selected = f.list.Entries[f.selectedIndex].Name
		a.invalidate()
		return
	}
	first := f.anchor - 1
	if first < 0 && f.selected != "" {
		first = slices.IndexFunc(f.shown, func(i int) bool { return f.list.Entries[i].Name == f.selected })
	}
	if first < 0 {
		first = row
	}
	lo, hi := row, row
	if shift {
		lo, hi = min(first, row), max(first, row)
	}
	picked := make(map[int]bool)
	if ctrl {
		maps.Copy(picked, f.multi)
		if f.selected != "" && f.list.Entries[f.shown[first]].RegularFile(f.list.Path) {
			picked[first] = true
		}
	}
	if !shift && picked[row] {
		delete(picked, row)
	} else if !a.pickRange(picked, lo, hi) {
		return
	}
	if !shift {
		first = row
	}
	a.setGroup(picked, first, row)
}

func (a *desktop) selectAllFiles() {
	f := &a.files
	if f.loading || f.filtering || f.tasks || a.prefs.Folded || len(f.shown) == 0 {
		return
	}
	picked := make(map[int]bool)
	if a.pickRange(picked, 0, len(f.shown)-1) {
		a.setGroup(picked, 0, len(f.shown)-1)
	}
}

func (a *desktop) pickRange(picked map[int]bool, first, last int) bool {
	f := &a.files
	for i := first; i <= last; i++ {
		if !f.list.Entries[f.shown[i]].RegularFile(f.list.Path) {
			continue
		}
		picked[i] = true
		if len(picked) > remote.MaxFileBatch {
			a.problem(diag.Limit, fmt.Sprintf("每批最多下载 %d 个文件，请缩小选择范围", remote.MaxFileBatch))
			return false
		}
	}
	if len(picked) == 0 {
		a.toast("多选下载仅支持普通文件", false)
		return false
	}
	return true
}

func (a *desktop) setGroup(picked map[int]bool, anchor, cursor int) {
	f := &a.files
	f.clearPicked()
	if len(picked) == 1 {
		for i := range picked {
			f.selectedIndex = f.shown[i]
			f.selected = f.list.Entries[f.selectedIndex].Name
			f.anchor, f.cursor = i+1, i+1
		}
	} else if len(picked) > 1 {
		f.multi, f.anchor, f.cursor = picked, anchor+1, cursor+1
	}
	a.invalidate()
}

func (a *desktop) groupActions() []menuItem {
	t, request, group := a.active, a.files.request, a.files.multi
	return []menuItem{
		menuAction(fmt.Sprintf("下载选中的 %d 个文件…\tEnter", len(group)), func() {
			if a.active != t || a.files.request != request || !maps.Equal(group, a.files.multi) {
				a.problem(diag.Stale, "文件选择已变化，请重新选择")
				return
			}
			a.downloadGroup()
		}),
		menuAction("取消多选\tEsc", func() { a.files.clearPicked(); a.invalidate() }),
	}
}

func (a *desktop) downloadGroup() { a.planDownloads(a.chooseFolder) }

func (a *desktop) planDownloads(pick func(string) string) {
	f, t := &a.files, a.active
	if !t.online() || f.loading || f.filtering || a.modal != nil || len(f.multi) < 2 {
		return
	}
	dir, request, group := f.list.Path, f.request, f.multi
	entries := make([]remote.Entry, 0, len(group))
	for _, i := range slices.Sorted(maps.Keys(group)) {
		entries = append(entries, f.list.Entries[f.shown[i]])
	}
	dest := pick(fmt.Sprintf("选择保存 %d 个文件的文件夹", len(entries)))
	if dest == "" {
		return
	}
	if a.closing || a.active != t || !t.online() || a.modal != nil || f.loading || f.filtering ||
		f.list.Path != dir || f.request != request || !maps.Equal(group, f.multi) {
		a.problem(diag.Stale, "会话、文件选择或目录已变化，未提交下载")
		return
	}
	go func() {
		if err := checkBatchNames(dir, dest, entries); err != nil {
			a.post(func() { a.warn(err) })
			return
		}
		a.submitBatch(len(entries), func(i int) error {
			name := entries[i].Name
			return a.remote.Download(t.id, path.Join(dir, name), filepath.Join(dest, name))
		})
	}()
}

// Run disk checks off the UI thread. The worker still commits with no-replace
// semantics in case another process creates a destination after this check.
func checkBatchNames(dir, dest string, entries []remote.Entry) error {
	if !filepath.IsAbs(dest) || len(entries) < 2 || len(entries) > remote.MaxFileBatch {
		return diag.New(diag.FilePath, "请选择有效的保存目录和文件")
	}
	names := make(map[string]bool)
	for _, e := range entries {
		if !e.RegularFile(dir) || suggestedName(e.Name) != e.Name {
			return diag.New(diag.FilePath, "所选文件中有名称不适用于 Windows，请单独下载并另取文件名")
		}
		key := strings.ToUpper(e.Name)
		if names[key] {
			return diag.Errorf(diag.Exists, "所选文件名在 Windows 下可能重名，请单独另存为 · %s", e.Name)
		}
		names[key] = true
		if _, err := os.Lstat(filepath.Join(dest, e.Name)); err == nil {
			return diag.Errorf(diag.Exists, "本批未开始，保存目录已有同名文件 · %s", e.Name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return diag.Errorf(diag.FileIO, "无法检查保存路径 · %w", err)
		}
	}
	return nil
}
