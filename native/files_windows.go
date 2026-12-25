package main

import (
	"cmp"
	"crypto/rand"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

type task struct {
	remote.Transfer
	tab, host string
}

func (j task) busy() bool { return j.State == "queued" || j.State == "running" }
func (a *desktop) pendingCount() int {
	n := 0
	for _, j := range a.transfers {
		if j.busy() {
			n++
		}
	}
	return n
}
func (a *desktop) transfer(session string, next remote.Transfer) {
	idx := slices.IndexFunc(a.transfers, func(j task) bool { return j.ID == next.ID })
	if idx >= 0 {
		if !a.transfers[idx].busy() {
			return
		}
		a.transfers[idx].Transfer = next
	} else {
		j := task{Transfer: next, tab: session}
		if t := a.tabByID(session); t != nil {
			j.host = t.p.Name
		}
		a.transfers = slices.Insert(a.transfers, 0, j)
	}
	done := 0
	a.transfers = slices.DeleteFunc(a.transfers, func(t task) bool {
		if t.busy() {
			return false
		}
		done++
		return done > 50
	})
	switch next.State {
	case "done":
		title := "下载完成 · "
		if next.Direction == "upload" {
			title = "上传完成 · "
			if a.active != nil && a.active.id == session && a.files.list.Path == path.Dir(next.Remote) {
				a.files.dirty = true
				win.SetTimer(a.hwnd, reloadTimer, 260, 0)
			}
		}
		if next.Direction == "archive" {
			title = "打包下载完成 · "
			if next.Message != "" {
				title = next.Message + " · "
			}
		}
		a.toast(title+next.Name, false)
	case "failed":
		a.toast(next.Name+" · "+next.Message, true)
	}
	a.schedule()
}

type fileView struct {
	list                                           remote.Listing
	shown                                          []int
	selected                                       string
	sort                                           int
	desc                                           bool
	back, next                                     []string
	scroll, treeScroll, tasksScroll, selectedIndex int
	tree                                           []treeRow
	treeHidden                                     bool
	tasks, loading, dirty, editingPath             bool
	error                                          string
	branchCache                                    []branch
	expanded                                       map[string]bool
	request                                        string
}
type branch struct {
	dir     string
	folders []string
}

func (a *desktop) loadFiles(dir, mode string) {
	t := a.active
	if !t.online() {
		return
	}
	if dir == "" {
		dir = "."
	}
	f := &a.files
	// A new request ID protects against stale replies when tabs are switched,
	// the same tab is re-opened or several directory jumps happen in quick succession.
	id := rand.Text()
	f.request = id
	f.loading = true
	f.error = ""
	a.invalidate()
	go func() {
		l, err := a.remote.List(t.id, dir)
		a.post(func() {
			if a.active != t || !t.online() || a.files.request != id {
				return
			}
			f := &a.files
			f.loading = false
			old := f.list.Path
			if err != nil {
				if old == "" {
					f.error = err.Error()
				} else {
					a.warn(err)
				}
				a.set("path", old)
				a.invalidate()
				return
			}
			if old != l.Path {
				if old != "" {
					switch mode {
					case "back":
						f.next = pushRecent(f.next, old)
						if n := len(f.back); n > 0 {
							f.back = f.back[:n-1]
						}
					case "next":
						f.back = pushRecent(f.back, old)
						if n := len(f.next); n > 0 {
							f.next = f.next[:n-1]
						}
					default:
						f.back = pushRecent(f.back, old)
						f.next = nil
					}
				}
				f.selected = ""
				f.scroll = 0
				f.treeScroll = 0
				a.set("filter", "")
			}
			t.path = l.Path
			f.list = l
			f.cache(l)
			for p := l.Path; ; p = path.Dir(p) {
				f.expanded[p] = true
				if p == "/" {
					break
				}
			}
			offset := f.scroll
			if mode != "reload" || win.GetFocus() != a.fieldsHandle("path") {
				a.set("path", l.Path)
			}
			a.filterFiles()
			if mode == "reload" && old == l.Path {
				f.scroll = offset
			}
			if l.Skipped > 0 {
				a.toast(fmt.Sprintf("%d 个文件名无法以 UTF-8 显示，已跳过", l.Skipped), true)
			}
			if f.dirty {
				win.SetTimer(a.hwnd, reloadTimer, 150, 0)
			}
		})
	}()
}
func (a *desktop) reloadFiles() {
	f := &a.files
	if !a.active.online() || f.loading {
		return
	}
	f.dirty = false
	a.loadFiles(f.list.Path, "reload")
}
func pushRecent(old []string, s string) []string {
	if len(old) >= 48 {
		old = slices.Delete(old, 0, 1)
	}
	return append(old, s)
}
func (f *fileView) cache(l remote.Listing) {
	f.tree = nil
	if len(f.expanded) > 128 || f.expanded == nil {
		f.expanded = map[string]bool{}
	}
	f.branchCache = slices.DeleteFunc(f.branchCache, func(v branch) bool { return v.dir == l.Path })
	b := branch{dir: l.Path}
	for _, e := range l.Entries {
		if e.Kind == "dir" && len(b.folders) < 4096 {
			b.folders = append(b.folders, e.Name)
		}
	}
	f.branchCache = append(f.branchCache, b)
	total := 0
	for i := len(f.branchCache) - 1; i >= 0; i-- {
		total += len(f.branchCache[i].folders)
		if total > 8192 || len(f.branchCache)-i > 32 {
			f.branchCache = slices.Delete(f.branchCache, 0, i+1)
			break
		}
	}
}
func (f *fileView) subdirs(p string) ([]string, bool) {
	for _, b := range f.branchCache {
		if b.dir == p {
			return b.folders, true
		}
	}
	return nil, false
}
func (a *desktop) expand(p string) {
	t := a.active
	if !t.online() {
		return
	}
	f := &a.files
	if _, ok := f.subdirs(p); ok && f.expanded[p] {
		delete(f.expanded, p)
		f.tree = nil
		a.invalidate()
		return
	}
	current := f.request
	go func() {
		list, err := a.remote.List(t.id, p)
		a.post(func() {
			if a.active != t || !t.online() || a.files.request != current {
				return
			}
			if err != nil {
				a.warn(err)
				return
			}
			a.files.cache(list)
			a.files.expanded[p] = true
			a.invalidate()
		})
	}()
}
func (a *desktop) filterFiles() {
	f := &a.files
	query := strings.ToLower(strings.TrimSpace(a.value("filter")))
	f.shown = f.shown[:0]
	f.scroll = 0
	found := false
	for i, e := range f.list.Entries {
		if !a.prefs.ShowHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(e.Name), query) {
			continue
		}
		f.shown = append(f.shown, i)
		if e.Name == f.selected {
			found = true
		}
	}
	if !found {
		f.selected = ""
	}
	// Sort the filtered indices, never the source snapshot or the tree cache.
	keys := make([]string, 0)
	if f.sort == 2 {
		keys = make([]string, len(f.list.Entries))
		for _, i := range f.shown {
			keys[i] = fileType(f.list.Entries[i])
		}
	}
	slices.SortFunc(f.shown, func(i, j int) int {
		l, r := f.list.Entries[i], f.list.Entries[j]
		if (l.Kind == "dir") != (r.Kind == "dir") {
			if l.Kind == "dir" {
				return -1
			}
			return 1
		}
		var n int
		switch f.sort {
		case 1:
			if l.Kind != "dir" {
				n = cmp.Compare(l.Size, r.Size)
			}
		case 2:
			n = strings.Compare(keys[i], keys[j])
		case 3:
			n = cmp.Compare(l.Modified, r.Modified)
		case 4:
			n = strings.Compare(l.Mode, r.Mode)
		case 5:
			n = strings.Compare(l.Owner, r.Owner)
		}
		if n == 0 {
			n = compareNames(l.Name, r.Name)
		}
		if f.desc {
			return -n
		}
		return n
	})
	a.invalidate()
}
func (a *desktop) sortFiles(column int, desc bool) {
	if column < 0 || column >= len(fileColumns) {
		return
	}
	a.files.sort, a.files.desc = column, desc
	if t := a.active; t != nil {
		t.fileSort, t.fileDesc = column, desc
	}
	a.filterFiles()
}

func (a *desktop) currentFile() (remote.Entry, bool) {
	f := &a.files
	if f.selected != "" {
		if f.selectedIndex >= 0 && f.selectedIndex < len(f.list.Entries) && f.list.Entries[f.selectedIndex].Name == f.selected {
			return f.list.Entries[f.selectedIndex], true
		}
		for i, e := range f.list.Entries {
			if e.Name == f.selected {
				f.selectedIndex = i
				return e, true
			}
		}
	}
	return remote.Entry{}, false
}
func (a *desktop) fileUp() {
	if dir := a.files.list.Path; dir != "" && dir != "/" {
		a.loadFiles(path.Dir(dir), "go")
	}
}
func (a *desktop) openFile(e remote.Entry) {
	if e.Kind == "dir" || e.Kind == "link" {
		a.loadFiles(path.Join(a.files.list.Path, e.Name), "go")
		return
	}
	a.download(e)
}
func (a *desktop) upload(files []string) {
	t, dir := a.active, a.files.list.Path
	if !t.online() || dir == "" || a.files.loading {
		return
	}
	if files == nil {
		files = a.chooseFiles("选择上传到 "+dir+" 的文件", "", false, true)
	}
	if len(files) == 0 {
		return
	}
	if len(files) > 100 {
		a.toast("请分批上传，每批最多 100 个文件", true)
		return
	}
	go func() {
		for _, p := range files {
			if e := a.remote.Upload(t.id, dir, p); e != nil {
				a.post(func() { a.warn(e) })
				return
			}
		}
	}()
}
func suggestedName(p string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("<>:\"/\\|?*", r) {
			return '_'
		}
		return r
	}, path.Base(p))
	s = strings.TrimRight(s, ". ")
	if !filepath.IsLocal(s) || s == "" || s == "." {
		return "download.dat"
	}
	return s
}
func (a *desktop) download(e remote.Entry) {
	t := a.active
	if !t.online() || e.Kind == "special" || e.Kind == "dir" || e.Name == "" {
		return
	}
	remotePath := path.Join(a.files.list.Path, e.Name)
	dest := a.chooseFiles("下载文件", suggestedName(remotePath), true, false)
	if len(dest) != 1 {
		return
	}
	go func() {
		if err := a.remote.Download(t.id, remotePath, dest[0]); err != nil {
			a.post(func() { a.warn(err) })
		}
	}()
}
func (a *desktop) selectedTarget() (remote.Entry, bool) {
	f := &a.files
	if !a.active.online() || f.loading || f.tasks || a.prefs.Folded || f.editingPath {
		return remote.Entry{}, false
	}
	e, ok := a.currentFile()
	return e, ok && e.SafeTarget(f.list.Path)
}

func (a *desktop) requestDeleteFile() {
	e, ok := a.selectedTarget()
	if !ok || a.modal != nil {
		return
	}
	title := "删除远程文件"
	if e.Kind == "dir" {
		title = "删除远程空文件夹"
	}
	a.display(&popup{kind: "delete-file", title: title, icon: "Trash2", tab: a.active, dir: a.files.list.Path, entry: e}, "terminal")
}

func (a *desktop) applyDeleteFile(d *popup) {
	if a.modal != d || d.kind != "delete-file" || d.busy {
		return
	}
	e, ok := a.selectedTarget()
	if !ok || a.active != d.tab || a.files.list.Path != d.dir || e != d.entry {
		a.dismiss()
		a.toast("会话、目录或文件已变化，请重新选择", true)
		return
	}
	d.busy = true
	a.invalidate()
	go func() {
		var err error
		title := "已删除远程文件 · "
		if d.entry.Kind == "dir" {
			title = "已删除空文件夹 · "
			err = a.remote.DeleteEmptyDir(d.tab.id, d.dir, d.entry)
		} else {
			err = a.remote.DeleteFile(d.tab.id, d.dir, d.entry)
		}
		a.post(func() {
			if a.modal == d {
				a.dismiss()
			}
			if err != nil {
				a.warn(err)
			} else {
				a.toast(title+d.entry.Name, false)
			}
			if d.tab == a.active && a.files.list.Path == d.dir {
				a.files.selected = ""
				a.reloadFiles()
			}
		})
	}()
}

func (a *desktop) drawFiles(r rect) {
	c, f, t := &a.c, &a.files, a.active
	c.fill(r, white)
	y := r.y + 4
	c.fill(rect{r.x, y, r.w, 32}, rail)
	c.fill(rect{r.x, y + 32, r.w, 1}, border)
	for i, key := range []string{"文件", "传输列表"} {
		icon, id := "FolderOpen", "file-tab"
		if i > 0 {
			icon, id = "ArrowDownUp", "task-tab"
			if count := a.pendingCount(); count > 0 {
				key += " (" + strconv.Itoa(count) + ")"
			}
		}
		tint := label
		x, w := r.x+12, 65
		if i == 1 {
			x += 75
			w = 119
		}
		if f.tasks == (i == 1) {
			tint = blue
			c.fill(rect{x, y + 31, min(w, c.measure(key, 13, normal)+36), 2}, blue)
		}
		a.link(id, rect{x, y, w, 30}, key, icon, tint, func() {
			f.tasks = i == 1
			if a.prefs.Folded {
				a.foldFiles()
			}
			a.invalidate()
		})
	}
	arrow := "ChevronDown"
	if a.prefs.Folded {
		arrow = "ChevronUp"
	}
	a.tool("fold", rect{r.right() - 36, y + 2, 28, 28}, arrow, "展开或收起文件区", label, a.foldFiles)
	if a.prefs.Folded {
		return
	}
	if f.tasks {
		a.drawTransfers(rect{r.x, y + 33, r.w, r.h - 37})
		return
	}
	if t.online() {
		q := rect{r.right() - 214, y + 4, 169, 24}
		c.box(q, white, border, 5)
		c.symbol(rect{q.x + 7, q.y + 5, 14, 14}, "Search", dim)
		a.field("filter", rect{q.x + 27, q.y + 3, q.w - 34, 18}, "", "筛选当前目录", textColor, white, normal, 12, false)
	}
	y += 33
	c.fill(rect{r.x, y + 39, r.w, 1}, border)
	x := r.x + 9
	usable := t.online() && f.list.Path != "" && !f.loading
	fieldTool := func(id, icon, title string, enabled bool, fn func()) {
		if !enabled {
			fn = nil
		}
		tint := label
		if id == "tree" && !a.prefs.NoTree || id == "hidden" && a.prefs.ShowHidden {
			tint = blue
		}
		a.tool(id, rect{x, y + 6, 27, 27}, icon, title, tint, fn)
		x += 29
	}
	fieldTool("tree", "FolderTree", "显示或隐藏目录树", true, func() { a.prefs.NoTree = !a.prefs.NoTree; a.prefsChanged() })
	fieldTool("back", "ArrowLeft", "后退", usable && len(f.back) > 0, func() {
		if n := len(f.back); n > 0 && !f.loading {
			a.loadFiles(f.back[n-1], "back")
		}
	})
	fieldTool("next", "ArrowRight", "前进", usable && len(f.next) > 0, func() {
		if n := len(f.next); n > 0 && !f.loading {
			a.loadFiles(f.next[n-1], "next")
		}
	})
	fieldTool("up", "ArrowUp", "上级目录", usable && f.list.Path != "/", a.fileUp)
	fieldTool("homeDir", "House", "主目录", t.online(), func() { a.loadFiles(".", "go") })
	wideTools := r.w >= 800
	pr := rect{x + 4, y + 6, r.right() - x - 333, 27}
	if wideTools {
		pr.w -= 58
	}
	compact := pr.w < 180
	if compact {
		pr.w += 72
	}
	c.box(pr, white, border, 5)
	if t.online() && (f.editingPath || f.list.Path == "") {
		a.field("path", pr.pad(9, 4), f.list.Path, "输入远程路径后按 Enter", label, white, normal, 12, false)
	} else if t.online() {
		a.drawPath(pr, f.list.Path)
	} else {
		c.text(pr.pad(9, 0), "远程路径", 12, normal, hint, left)
	}
	x = pr.right() + 6
	fieldTool("refresh", "RefreshCw", "刷新目录 · F5", t.online() && !f.loading, a.reloadFiles)
	x += 5
	c.fill(rect{x, y + 11, 1, 18}, border)
	x += 7
	selected, has := a.currentFile()
	for i, icon := range []string{"Upload", "Download"} {
		title := []string{"上传", "下载"}[i]
		var fn func()
		if usable && i == 0 {
			fn = func() { a.upload(nil) }
		} else if usable && has && selected.Kind != "dir" && selected.Kind != "special" {
			fn = func() { a.download(selected) }
		}
		if compact {
			fieldTool(icon, icon, title, fn != nil, fn)
		} else {
			a.link(icon, rect{x, y + 5, 61, 29}, title, icon, label, fn)
			x += 65
		}
	}
	if wideTools {
		fieldTool("new-file", "SquarePlus", "新建空白文件", usable, a.newFile)
		fieldTool("edit-file", "SquarePen", "编辑文本 · F4", usable && has && selected.RegularFile(f.list.Path), func() { a.openDocument(selected, "", true, "") })
	}
	fieldTool("mkdir", "FolderPlus", "新建文件夹", usable, func() { a.fileName("") })
	var remove func()
	if _, ok := a.selectedTarget(); ok {
		remove = a.requestDeleteFile
	}
	a.tool("delete-file", rect{x, y + 6, 27, 27}, "Trash2", "删除所选文件或空文件夹 · Del", red, remove)
	x += 29
	eye := "EyeOff"
	if a.prefs.ShowHidden {
		eye = "Eye"
	}
	fieldTool("hidden", eye, "切换隐藏文件", t.online(), func() { a.prefs.ShowHidden = !a.prefs.ShowHidden; a.filterFiles(); a.prefsChanged() })
	fieldTool("sort-files", "ArrowDownUp", "排序方式", usable, func() { a.menu(a.sortChoices()...) })
	fieldTool("more-files", "Ellipsis", "更多文件操作", usable, a.moreFileActions)
	y += 40
	area := rect{r.x, y, r.w, r.bottom() - y}
	if !a.prefs.NoTree {
		ww := clamp(r.w*18/100, 128, 260)
		a.loc.tree = rect{r.x, y, ww, area.h}
		a.drawTree(a.loc.tree)
		area.x += ww
		area.w -= ww
	}
	a.loc.table = area
	a.drawTable(area)
}

func (a *desktop) editPath() {
	if !a.active.online() {
		return
	}
	if a.prefs.Folded {
		a.foldFiles()
	}
	a.files.tasks = false
	a.files.editingPath = true
	a.set("path", a.files.list.Path)
	a.focusNext = "path"
	a.invalidate()
}
func (a *desktop) drawPath(r rect, dir string) {
	c := &a.c
	a.area("change-path", r, "编辑远程路径 · Ctrl+L", a.editPath)
	if a.hot == "change-path" {
		c.symbol(rect{r.right() - 23, r.y + 6, 14, 14}, "SquarePen", dim)
	}
	// Fit the leaf and as many parent folders as the available width allows.
	type part struct {
		dir, label string
		width      int
	}
	var trail []part
	room := r.w - 34
	for p := dir; p != ""; p = path.Dir(p) {
		label := path.Base(p)
		width := c.measure(label, 12, normal) + 15
		if width > room && len(trail) > 0 {
			break
		}
		trail = append(trail, part{p, label, min(width, room)})
		room -= width + 14
		if p == "/" || room < 22 {
			break
		}
	}
	x := r.x + 4
	for i := len(trail) - 1; i >= 0; i-- {
		comp := trail[i]
		link := rect{x, r.y + 3, comp.width, r.h - 6}
		id := "crumb" + comp.dir
		tint := label
		if i == 0 {
			tint = textColor
		} else {
			if a.hot == id {
				c.box(link, pale, pale, 3)
				tint = blue
			}
			a.area(id, link, comp.dir, func() { a.loadFiles(comp.dir, "go") })
		}
		c.text(link.pad(5, 0), comp.label, 12, normal, tint, center)
		x += link.w
		if i > 0 {
			c.symbol(rect{x, r.y + 7, 13, 13}, "ChevronRight", hint)
			x += 14
		}
	}
}

type treeRow struct {
	parent, name     string
	depth            int
	expandable, open bool
}

// Rebuild only when the folder cache or visibility changes. A row refers to
// its parent path, so siblings don't hold thousands of duplicate path strings.
func (f *fileView) treeRows(showHidden bool) []treeRow {
	if f.tree != nil && f.treeHidden == showHidden {
		return f.tree
	}
	f.treeHidden = showHidden
	var visit func(parent, name string, depth int)
	f.tree = nil
	visit = func(parent, name string, depth int) {
		p := path.Join(parent, name)
		names, cached := f.subdirs(p)
		open := f.expanded[p]
		f.tree = append(f.tree, treeRow{parent, name, depth, !cached || len(names) > 0, open && cached})
		if !open || depth >= 64 {
			return
		}
		prefix := strings.TrimSuffix(p, "/") + "/"
		trail := ""
		if f.list.Path != p && strings.HasPrefix(f.list.Path, prefix) {
			trail, _, _ = strings.Cut(strings.TrimPrefix(f.list.Path, prefix), "/")
		}
		if trail != "" && !slices.Contains(names, trail) {
			visit(p, trail, depth+1)
		}
		for _, child := range names {
			if !showHidden && strings.HasPrefix(child, ".") && child != trail {
				continue
			}
			visit(p, child, depth+1)
		}
	}
	visit("", "/", 0)
	return f.tree
}

func (a *desktop) drawTree(r rect) {
	c, f := &a.c, &a.files
	c.fill(r, rail)
	c.fill(rect{r.right() - 1, r.y, 1, r.h}, border)
	level := c.clip(r)
	defer c.restore(level)
	visible := max(1, r.h/27)
	rows := f.treeRows(a.prefs.ShowHidden)
	f.treeScroll = clamp(f.treeScroll, 0, len(rows)-visible)
	for i := f.treeScroll; i < min(len(rows), f.treeScroll+visible+1); i++ {
		row := rows[i]
		p := path.Join(row.parent, row.name)
		y := r.y + (i-f.treeScroll)*27
		node := rect{r.x, y, r.w - 1, 27}
		id := "folder" + p
		active := p == f.list.Path
		if active || id == a.hot {
			c.fill(node, pale)
		}
		x := r.x + 5 + min(row.depth*14, max(0, r.w-75))
		if a.active.online() {
			if row.expandable {
				arrow := "ChevronRight"
				if row.open {
					arrow = "ChevronDown"
				}
				a.tool("expand"+p, rect{x - 2, y + 3, 21, 21}.cut(r), arrow, "展开或收起 "+p, dim, func() { a.expand(p) })
			}
			a.area(id, rect{x + 18, y, max(1, r.right()-x-18), 27}.cut(r), p, func() { a.loadFiles(p, "go") })
		}
		icon, tint := "Folder", label
		if active {
			icon, tint = "FolderOpen", blue
		}
		c.symbol(rect{x + 18, y + 6, 16, 16}, icon, amber)
		c.text(rect{x + 39, y, r.right() - x - 43, 27}, row.name, 12, normal, tint, left)
	}
	a.scrollMark(r, len(rows), visible, f.treeScroll)
}

func (a *desktop) scrollMark(r rect, count, visible, offset int) {
	if count <= visible || r.h < 20 {
		return
	}
	h := max(15, r.h*visible/count)
	a.c.box(rect{r.right() - 5, r.y + (r.h-h)*offset/(count-visible), 4, h}, 0xb8c8db, 0xb8c8db, 2)
}
