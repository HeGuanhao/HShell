package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/guard"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

type task struct {
	remote.Transfer
	tab, host string
}

func (j task) busy() bool { return j.State == "queued" || j.State == "running" }

// Keep the row compact enough to show the path. The status bar can show
// the complete login, even when two saved connections have the same name.
func (a *desktop) transferSource(j task) (row, detail string) {
	for i, t := range a.tabs {
		if t.id == j.tab {
			return fmt.Sprintf("终端 %d · %s", i+1, t.p.Name), terminalLabel(i, t.p)
		}
	}
	// A closed tab's old number may now refer to a different terminal.
	return j.host, j.host
}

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
	if next.State == "failed" || next.State == "unknown" || next.State == "cleanup" {
		if next.Code == "" {
			next.Code = diag.Transfer
		}
		next.Message = next.Code.Text(next.Message)
	}
	idx := slices.IndexFunc(a.transfers, func(j task) bool { return j.ID == next.ID })
	if idx >= 0 {
		if !a.transfers[idx].busy() && next.State != "queued" {
			return
		}
		a.transfers[idx].Transfer = next
		a.transfers[idx].tab = session
	} else {
		j := task{Transfer: next, tab: session}
		if t := a.tabByID(session); t != nil {
			j.host = connectionLabel(t.p)
		}
		a.transfers = slices.Insert(a.transfers, 0, j)
	}
	done := 0
	a.transfers = slices.DeleteFunc(a.transfers, func(t task) bool {
		if t.busy() || t.Persisted {
			return false
		}
		done++
		return done > 50
	})
	a.transferSound(next.State)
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
		if next.Folder && next.Message != "" {
			title += next.Message + " · "
		}
		if next.BytesPerSecond > 0 {
			title += "平均 " + pretty(next.BytesPerSecond) + "/s · "
		}
		a.toast(title+next.Name, false)
	case "failed", "unknown", "cleanup":
		a.lastCode = next.Code
		a.toast(next.Message+" · "+next.Name, true)
	}
	a.schedule()
}

func (a *desktop) restoreTransfers(t *sessionTab) {
	go func() {
		tasks, err := a.remote.Recover(t.id)
		if err == nil && len(tasks) == 0 {
			return
		}
		a.post(func() {
			if a.tabByID(t.id) != t || !t.online() {
				return
			}
			if err != nil {
				a.problem(diag.Checkpoint, "读取传输断点失败 · "+err.Error())
			}
			added := 0
			for _, next := range tasks {
				if slices.ContainsFunc(a.transfers, func(j task) bool { return j.ID == next.ID }) {
					continue
				}
				a.transfers = append(a.transfers, task{Transfer: next, tab: t.id, host: connectionLabel(t.p)})
				added++
			}
			if added > 0 {
				a.toast(fmt.Sprintf("发现 %d 个未完成任务，可在传输列表继续或清理", added), false)
			}
			a.invalidate()
		})
	}()
}

func (a *desktop) retryTransfer(j task, discard bool) {
	var target string
	for _, t := range a.tabs {
		if t.online() && a.remote.Matches(t.id, j.Transfer) {
			target = t.id
			if t == a.active || t.id == j.tab {
				break
			}
		}
	}
	if target == "" {
		a.problem(diag.Owner, "请先重新连接原主机，主机指纹和登录用户必须一致")
		return
	}
	if discard && !a.confirm("取消传输并清理", "清理「"+j.Name+"」的临时文件和断点？已提交的目标文件不会被删除。") {
		return
	}
	go func() {
		var err error
		if discard {
			err = a.remote.Discard(target, j.Transfer)
		} else {
			err = a.remote.Resume(target, j.Transfer)
		}
		if err != nil {
			a.post(func() { a.warn(err) })
		}
	}()
}

type fileView struct {
	cancelLoad, cancelFilter                       context.CancelFunc
	filtering                                      bool
	list                                           remote.Listing
	shown                                          []int
	selected                                       string
	multi                                          map[int]bool
	anchor, cursor                                 int // one-based visible rows, zero means no anchor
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
	f.cancelWork()
	f.resetGroup()
	ctx, stop := context.WithCancel(context.Background())
	f.cancelLoad = stop
	f.request = id
	f.loading = true
	f.error = ""
	a.invalidate()
	go func() {
		defer stop()
		l, err := a.remote.ListContext(ctx, t.id, dir)
		tree := directoryBranch(l)
		a.post(func() {
			if a.active != t || !t.online() || a.files.request != id {
				return
			}
			f := &a.files
			f.loading = false
			old := f.list.Path
			if err != nil {
				if old == "" {
					f.error = a.errorText(diag.Of(err, diag.SFTP), err.Error())
				} else {
					if f.shown == nil {
						a.filterFiles()
					}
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
				f.clearPicked()
				f.scroll = 0
				f.treeScroll = 0
				a.set("filter", "")
			}
			t.path = l.Path
			t.visited(l.Path)
			f.list = l
			f.shown = nil
			f.cacheBranch(tree)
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
				a.problem(diag.FilePath, fmt.Sprintf("%d 个文件名无法以 UTF-8 显示，已跳过", l.Skipped))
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
func (f *fileView) cancelWork() {
	if f.cancelLoad != nil {
		f.cancelLoad()
		f.cancelLoad = nil
	}
	if f.cancelFilter != nil {
		f.cancelFilter()
		f.cancelFilter = nil
	}
	f.filtering = false
}
func directoryBranch(l remote.Listing) branch {
	b := branch{dir: l.Path}
	for _, e := range l.Entries {
		if e.Kind == "dir" {
			b.folders = append(b.folders, e.Name)
		}
		if len(b.folders) >= 4096 {
			break
		}
	}
	slices.SortFunc(b.folders, compareNames)
	return b
}
func (f *fileView) cache(l remote.Listing) { f.cacheBranch(directoryBranch(l)) }
func (f *fileView) cacheBranch(b branch) {
	f.tree = nil
	if len(f.expanded) > 128 || f.expanded == nil {
		f.expanded = map[string]bool{}
	}
	f.branchCache = slices.DeleteFunc(f.branchCache, func(v branch) bool { return v.dir == b.dir })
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
		tree := directoryBranch(list)
		a.post(func() {
			if a.active != t || !t.online() || a.files.request != current {
				return
			}
			if err != nil {
				a.warn(err)
				return
			}
			a.files.cacheBranch(tree)
			a.files.expanded[p] = true
			a.invalidate()
		})
	}()
}
func (a *desktop) filterFiles() { a.filterDirectory(false) }
func (a *desktop) filterDirectory(debounce bool) {
	f := &a.files
	f.resetGroup()
	if f.cancelFilter != nil {
		f.cancelFilter()
		f.cancelFilter = nil
	}
	f.filtering = false
	entries, shown := f.list.Entries, f.shown
	query := strings.ToLower(strings.TrimSpace(a.value("filter")))
	hidden, column, desc := a.prefs.ShowHidden, f.sort, f.desc
	selected := f.selected
	f.scroll = 0
	apply := func(rows []int, found int) {
		f.shown = rows
		f.filtering = false
		if f.selected == selected {
			if found < 0 {
				f.selected = ""
			}
			f.selectedIndex = found
		}
		a.invalidate()
	}
	if len(entries) <= 2048 {
		apply(filteredRows(context.Background(), entries, shown[:0], query, selected, hidden, column, desc))
		return
	}
	// Large listings are immutable. Do not pass the UI's backing slice to a worker.
	ctx, cancel := context.WithCancel(context.Background())
	f.cancelFilter = cancel
	f.filtering = true
	f.shown = nil
	a.invalidate()
	if a.sortGate == nil {
		a.sortGate = make(chan struct{}, 1)
	}
	gate := a.sortGate
	go func() {
		if debounce {
			timer := time.NewTimer(120 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		}
		select {
		case gate <- struct{}{}:
		case <-ctx.Done():
			return
		}
		rows, found := filteredRows(ctx, entries, nil, query, selected, hidden, column, desc)
		<-gate
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if ctx.Err() == nil {
				apply(rows, found)
				f.cancelFilter = nil
				cancel()
			}
		})
	}()
}

func filteredRows(ctx context.Context, entries []remote.Entry, shown []int, query, selected string, hidden bool, column int, desc bool) ([]int, int) {
	found := -1
	if cap(shown) < len(entries) && query == "" {
		shown = make([]int, 0, len(entries))
	}
	for i, e := range entries {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, -1
		}
		if !hidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(e.Name), query) {
			continue
		}
		shown = append(shown, i)
		if e.Name == selected {
			found = i
		}
	}
	if column == serverOrder {
		return shown, found
	}
	// Sort the filtered indices, never the source snapshot or the tree cache.
	keys := make([]string, 0)
	if column == 2 {
		keys = make([]string, len(entries))
		for _, i := range shown {
			keys[i] = fileType(entries[i])
		}
	}
	slices.SortFunc(shown, func(i, j int) int {
		l, r := entries[i], entries[j]
		if (l.Kind == "dir") != (r.Kind == "dir") {
			if l.Kind == "dir" {
				return -1
			}
			return 1
		}
		var n int
		switch column {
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
		if desc {
			return -n
		}
		return n
	})
	return shown, found
}

const serverOrder = -1

func (a *desktop) sortFiles(column int, desc bool) {
	if column < serverOrder || column >= len(fileColumns) {
		return
	}
	if column == serverOrder {
		desc = false
	}
	a.files.sort, a.files.desc = column, desc
	if t := a.active; t != nil {
		t.fileSort, t.fileDesc = column, desc
	}
	a.filterFiles()
}

func (a *desktop) currentFile() (remote.Entry, bool) {
	f := &a.files
	if f.filtering || len(f.multi) > 0 {
		return remote.Entry{}, false
	}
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
func (a *desktop) uploadFolder() { a.pickFolder(true, remote.Entry{}, a.chooseFolder) }

func (a *desktop) pickFolder(upload bool, e remote.Entry, pick func(string) string) {
	t, f := a.active, &a.files
	dir, request := f.list.Path, f.request
	if !t.online() || dir == "" || f.loading || a.modal != nil || a.closing {
		return
	}
	title := "选择要上传到 " + dir + " 的文件夹（跳过链接，不合并同名目录）"
	if !upload {
		if !e.SafeTarget(dir) || e.Kind != "dir" {
			a.problem(diag.FilePath, "请选择有效的普通目录")
			return
		}
		title = "选择「" + e.Name + "」的保存位置（跳过链接，不合并同名目录）"
	}
	local := pick(title)
	if local == "" {
		return
	}
	now, ok := a.currentFile()
	if a.active != t || !t.online() || a.modal != nil || a.closing || f.loading || f.list.Path != dir || f.request != request ||
		!upload && (!ok || now != e || f.filtering) {
		a.problem(diag.Stale, "会话、目录或所选项目已变化，未提交传输")
		return
	}
	go func() {
		var err error
		if upload {
			err = a.remote.UploadFolder(t.id, dir, local)
		} else {
			err = a.remote.DownloadFolder(t.id, dir, e, local)
		}
		if err != nil {
			a.post(func() { a.warn(err) })
		}
	}()
}

func (a *desktop) upload(files []string) {
	t, dir := a.active, a.files.list.Path
	request := a.files.request
	if !t.online() || dir == "" || a.files.loading {
		return
	}
	if files == nil {
		files = a.chooseFiles("选择上传到 "+dir+" 的文件", "", false, true)
	}
	if len(files) == 0 {
		return
	}
	if len(files) > remote.MaxFileBatch {
		a.problem(diag.Limit, fmt.Sprintf("请分批上传，每批最多 %d 个文件", remote.MaxFileBatch))
		return
	}
	if a.active != t || !t.online() || a.modal != nil || a.closing || a.files.loading || a.files.list.Path != dir || a.files.request != request {
		a.problem(diag.Stale, "会话或目录已变化，未提交上传")
		return
	}
	a.planUploads(t, dir, files, a.confirm)
}

func uploadQuestion(files []string, matches map[string]remote.Transfer) string {
	var message strings.Builder
	fmt.Fprintf(&message, "本次选择的 %d 个文件中，有 %d 个上传任务可以继续。\n", len(files), len(matches))
	shown := 0
	for _, name := range files {
		job, ok := matches[name]
		if !ok {
			continue
		}
		if shown == 4 {
			message.WriteString("\n…")
			break
		}
		progress := "待校验"
		if job.Total > 0 {
			progress = fmt.Sprintf("已确认 %.1f%%", 100*float64(job.Completed)/float64(job.Total))
		}
		fmt.Fprintf(&message, "\n%s  ·  %s", job.Remote, progress)
		shown++
	}
	message.WriteString("\n\n将先核对本地源文件和服务器临时文件。校验不通过会停止，已提交的文件不会被覆盖。")
	if len(files) > len(matches) {
		message.WriteString("\n其余文件会按正常方式上传。")
	}
	message.WriteString("\n\n确定继续吗？选“否”会取消本次选择并保留原断点。")
	return message.String()
}

func (a *desktop) planUploads(t *sessionTab, dir string, files []string, ask func(string, string) bool) {
	files = slices.Clone(files)
	go func() {
		matches, err := a.remote.PendingUploads(t.id, dir, files)
		if err != nil {
			a.post(func() { a.warn(err) })
			return
		}
		if len(matches) == 0 {
			a.submitUploads(t.id, dir, files, matches)
			return
		}
		a.post(func() {
			current := func() bool {
				return !a.closing && a.active == t && t.online() && a.modal == nil && a.files.list.Path == dir && !a.files.loading
			}
			if !current() {
				a.problem(diag.Stale, "会话或目录已变化，请在传输列表中继续")
				return
			}
			if !ask("发现上传断点", uploadQuestion(files, matches)) {
				return
			}
			if !current() {
				a.problem(diag.Stale, "会话或目录已变化，未提交传输")
				return
			}
			go a.submitUploads(t.id, dir, files, matches)
		})
	}()
}
func (a *desktop) submitUploads(id, dir string, files []string, matches map[string]remote.Transfer) {
	a.submitBatch(len(files), func(i int) error {
		p := files[i]
		if previous, ok := matches[p]; ok {
			return a.remote.Resume(id, previous)
		}
		return a.remote.Upload(id, dir, p)
	})
}

func (a *desktop) submitBatch(count int, submit func(int) error) {
	var first error
	failed := 0
	for i := range count {
		if err := submit(i); err != nil {
			failed++
			if first == nil {
				first = err
			}
		}
	}
	if first != nil {
		a.post(func() {
			a.problem(diag.Of(first, diag.Transfer), fmt.Sprintf("已提交 %d 项，%d 项未加入队列。%s", count-failed, failed, first))
		})
	}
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
	if e.Kind == "dir" {
		a.pickFolder(false, e, a.chooseFolder)
		return
	}
	if !t.online() || e.Kind == "special" || e.Name == "" {
		return
	}
	remotePath := path.Join(a.files.list.Path, e.Name)
	dest := a.chooseFiles("下载文件（请选择新文件名）", suggestedName(remotePath), true, false)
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
	if !a.active.online() || f.loading || f.filtering || f.tasks || a.prefs.Folded || f.editingPath {
		return remote.Entry{}, false
	}
	e, ok := a.currentFile()
	return e, ok && e.SafeTarget(f.list.Path)
}

func (a *desktop) requestDeleteFile() {
	a.deleteSelection(false)
}

func (a *desktop) requestDeleteTree() {
	a.deleteSelection(true)
}

func (a *desktop) deleteSelection(tree bool) {
	e, ok := a.selectedTarget()
	if !ok || a.modal != nil || a.active.deleting || tree && !e.CanDeleteTree(a.files.list.Path) {
		return
	}
	d := &popup{kind: "delete-file", treeDelete: tree, title: "删除一级目录", icon: "Trash2", tab: a.active, dir: a.files.list.Path, entry: e}
	if e.Kind != "dir" || !guard.RootOrChild(path.Join(d.dir, e.Name)) {
		a.submitDelete(d)
		return
	}
	if tree {
		d.title = "永久删除一级目录"
	}
	a.display(d, "terminal")
}
func (a *desktop) applyDeleteFile(d *popup) {
	if a.modal != d || d.kind != "delete-file" || d.busy || d.tab.deleting {
		return
	}
	e, ok := a.selectedTarget()
	if !ok || a.active != d.tab || a.files.list.Path != d.dir || e != d.entry {
		a.dismiss()
		a.problem(diag.Stale, "会话、目录或文件已变化，请重新选择")
		return
	}
	if d.treeDelete && !e.CanDeleteTree(d.dir) {
		return
	}
	a.submitDelete(d)
}

func (a *desktop) confirmTreeEdits(ctx context.Context, d *popup) bool {
	answer := make(chan bool, 1)
	a.post(func() {
		ready := func() bool {
			return ctx.Err() == nil && !a.closing && !a.hidden && a.modal == nil &&
				a.active == d.tab && d.tab.online() && a.files.list.Path == d.dir
		}
		if !ready() {
			answer <- false
			return
		}
		message := login(d.tab.p) + "\n" + path.Join(d.dir, d.entry.Name) +
			"\n\n目录中有 .hshell-edit-*.part 文件，可能保留了中断保存的内容。" +
			"\n如需恢复，请选“否”，显示隐藏文件后先备份。" +
			"\n\n确认永久删除整个目录和这些文件？此操作无法撤销。"
		answer <- a.confirm("发现编辑临时文件", message) && ready()
	})
	select {
	case yes := <-answer:
		return yes
	case <-ctx.Done():
		return false
	case <-a.done:
		return false
	}
}

// Only the named folder operation can remove children. The Delete key
// never escalates to recursion, even when the directory isn't empty.
func (a *desktop) submitDelete(d *popup) {
	d.tab.deleting = true
	d.busy = true
	a.files.clearPicked()
	if d.treeDelete {
		if a.modal == d {
			a.dismiss()
		}
		a.toast("正在服务器上核对并删除目录 · "+d.entry.Name, false)
	}
	a.invalidate()
	go func() {
		var err error
		started := time.Now()
		title := "已删除远程文件 · "
		if d.treeDelete {
			title = "已删除整个远程目录 · "
			err = a.remote.DeleteTreeWithEditConfirmation(d.tab.id, d.dir, d.entry, func(ctx context.Context) bool {
				return a.confirmTreeEdits(ctx, d)
			})
		} else if d.entry.Kind == "dir" {
			title = "已删除空文件夹 · "
			err = a.remote.DeleteEmptyDir(d.tab.id, d.dir, d.entry)
		} else {
			err = a.remote.DeleteFile(d.tab.id, d.dir, d.entry)
		}
		elapsed := time.Since(started)
		a.post(func() {
			a.completedWait(elapsed, err)
			d.tab.deleting = false
			if a.modal == d {
				a.dismiss()
			}
			if err != nil {
				a.warn(err)
			} else {
				a.toast(title+d.entry.Name, false)
			}
			if d.tab == a.active && a.files.list.Path == d.dir {
				if a.files.selected == d.entry.Name {
					a.files.selected = ""
				}
				a.reloadFiles()
			}
		})
	}()
}

func (a *desktop) drawFiles(r rect) {
	ui := a.panelColors()
	c, f, t := &a.c, &a.files, a.active
	c.fill(r, ui.base)
	y := r.y + 4
	if a.floatFiles == nil {
		a.area("drag-files", rect{r.x, y, r.w - 68, 32}, "拖出为独立文件窗口", nil)
	}
	c.fill(rect{r.x, y, r.w, 32}, ui.rail)
	c.fill(rect{r.x, y + 32, r.w, 1}, ui.border)
	for i, key := range []string{"文件", "传输列表"} {
		icon, id := "FolderOpen", "file-tab"
		if i > 0 {
			icon, id = "ArrowDownUp", "task-tab"
			if count := a.pendingCount(); count > 0 {
				key += " (" + strconv.Itoa(count) + ")"
			}
		}
		tint := ui.label
		x, w := r.x+12, 65
		if i == 1 {
			x += 75
			w = 119
		}
		if f.tasks == (i == 1) {
			tint = ui.blue
			c.fill(rect{x, y + 31, min(w, c.measure(key, 13, normal)+36), 2}, ui.blue)
		}
		a.panelLink(id, rect{x, y, w, 30}, key, icon, tint, func() {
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
	end := r.right() - 36
	if a.floatFiles == nil {
		a.panelTool("fold", rect{end, y + 2, 28, 28}, arrow, "展开或收起文件区", ui.label, a.foldFiles)
		end -= 30
	}
	a.detachButton(false, rect{end, y + 2, 28, 28})
	available := end - r.x - 220
	if !a.prefs.Folded && !f.tasks && t.online() {
		available -= 178
		if len(f.multi) > 1 {
			available = 0
		}
	}
	a.drawTransferSummary(rect{r.x + 211, y + 1, available, 30}, false)
	if a.prefs.Folded {
		return
	}
	if f.tasks {
		a.drawTransfers(rect{r.x, y + 33, r.w, r.h - 37})
		return
	}
	if t.online() {
		q := rect{end - 178, y + 4, 169, 24}
		if room := q.x - r.x - 224; room >= 118 && len(f.multi) > 1 {
			c.text(rect{r.x + 213, y, room, 31}, fmt.Sprintf("已选 %d 个文件 · Enter 下载 · Esc 取消", len(f.multi)), 12, normal, ui.blue, left)
		}
		c.box(q, ui.base, ui.border, 5)
		c.symbol(rect{q.x + 7, q.y + 5, 14, 14}, "Search", ui.dim)
		a.field("filter", rect{q.x + 27, q.y + 3, q.w - 34, 18}, "", "筛选当前目录", ui.text, ui.base, normal, 12, false)
	}
	y += 33
	c.fill(rect{r.x, y + 39, r.w, 1}, ui.border)
	x := r.x + 9
	usable := t.online() && f.list.Path != "" && !f.loading
	fieldTool := func(id, icon, title string, enabled bool, fn func()) {
		if !enabled {
			fn = nil
		}
		tint := ui.label
		if id == "tree" && !a.prefs.NoTree || id == "hidden" && a.prefs.ShowHidden {
			tint = ui.blue
		}
		a.panelTool(id, rect{x, y + 6, 27, 27}, icon, title, tint, fn)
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
	pr := rect{x + 4, y + 6, r.right() - x - 362, 27}
	if wideTools {
		pr.w -= 58
	}
	compact := pr.w < 180
	if compact {
		pr.w += 72
	}
	c.box(pr, ui.base, ui.border, 5)
	if t.online() && (f.editingPath || f.list.Path == "") {
		a.field("path", pr.pad(9, 4), f.list.Path, "输入远程路径后按 Enter", ui.label, ui.base, normal, 12, false)
	} else if t.online() {
		a.drawPath(pr, f.list.Path)
	} else {
		c.text(pr.pad(9, 0), "远程路径", 12, normal, ui.hint, left)
	}
	x = pr.right() + 6
	fieldTool("refresh", "RefreshCw", "刷新目录 · F5", t.online() && !f.loading, a.reloadFiles)
	x += 5
	c.fill(rect{x, y + 11, 1, 18}, ui.border)
	x += 7
	selected, has := a.currentFile()
	for i, icon := range []string{"Upload", "Download"} {
		title := []string{"上传", "下载"}[i]
		if i == 1 {
			fieldTool("upload-folder", "FolderUp", "上传文件夹（含子目录及空文件夹）", usable, a.uploadFolder)
			if has && selected.Kind == "dir" {
				icon = "FolderDown"
				if compact {
					title = "下载文件夹"
				}
			}
		}
		var fn func()
		if usable && i == 0 {
			fn = func() { a.upload(nil) }
		} else if usable && len(f.multi) > 1 {
			fn = a.downloadGroup
		} else if usable && has && selected.Kind != "special" {
			fn = func() { a.download(selected) }
		}
		if compact {
			fieldTool(icon, icon, title, fn != nil, fn)
		} else {
			a.panelLink(icon, rect{x, y + 5, 61, 29}, title, icon, ui.label, fn)
			x += 65
		}
	}
	if wideTools {
		fieldTool("new-file", "SquarePlus", "新建空白文件", usable, a.newFile)
		fieldTool("edit-file", "SquarePen", "编辑文本 · F4", usable && has && selected.RegularFile(f.list.Path), func() { a.openDocument(selected, "", true, "") })
	}
	fieldTool("mkdir", "FolderPlus", "新建文件夹", usable, func() { a.fileName("") })
	var remove func()
	if _, ok := a.selectedTarget(); ok && !t.deleting {
		remove = a.requestDeleteFile
	}
	a.panelTool("delete-file", rect{x, y + 6, 27, 27}, "Trash2", "永久删除所选文件或空目录 · Del · 仅一级目录需确认", ui.red, remove)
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
	ui := a.panelColors()
	c := &a.c
	a.area("change-path", r, "编辑远程路径 · Ctrl+L", a.editPath)
	if a.hot == "change-path" {
		c.symbol(rect{r.right() - 23, r.y + 6, 14, 14}, "SquarePen", ui.dim)
	}
	// Fit the leaf and as many parent folders as the available width allows.
	type part struct {
		dir, name string
		width     int
	}
	var trail []part
	room := r.w - 34
	for p := dir; p != ""; p = path.Dir(p) {
		name := path.Base(p)
		width := c.measure(name, 12, normal) + 15
		if width > room && len(trail) > 0 {
			break
		}
		trail = append(trail, part{p, name, min(width, room)})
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
		tint := ui.label
		if i == 0 {
			tint = ui.text
		} else {
			if a.hot == id {
				c.box(link, ui.pale, ui.pale, 3)
				tint = ui.blue
			}
			a.area(id, link, comp.dir, func() { a.loadFiles(comp.dir, "go") })
		}
		c.text(link.pad(5, 0), comp.name, 12, normal, tint, center)
		x += link.w
		if i > 0 {
			c.symbol(rect{x, r.y + 7, 13, 13}, "ChevronRight", ui.hint)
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
	ui := a.panelColors()
	c, f := &a.c, &a.files
	c.fill(r, ui.rail)
	c.fill(rect{r.right() - 1, r.y, 1, r.h}, ui.border)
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
			c.fill(node, ui.pale)
		}
		x := r.x + 5 + min(row.depth*14, max(0, r.w-75))
		if a.active.online() {
			if row.expandable {
				arrow := "ChevronRight"
				if row.open {
					arrow = "ChevronDown"
				}
				a.panelTool("expand"+p, rect{x - 2, y + 3, 21, 21}.cut(r), arrow, "展开或收起 "+p, ui.dim, func() { a.expand(p) })
			}
			a.area(id, rect{x + 18, y, max(1, r.right()-x-18), 27}.cut(r), p, func() { a.loadFiles(p, "go") })
		}
		icon, tint := "Folder", ui.label
		if active {
			icon, tint = "FolderOpen", ui.blue
		}
		c.symbol(rect{x + 18, y + 6, 16, 16}, icon, ui.amber)
		c.text(rect{x + 39, y, r.right() - x - 43, 27}, row.name, 12, normal, tint, left)
	}
	a.scrollMark(r, len(rows), visible, f.treeScroll, ui.thumb)
}

func (a *desktop) scrollMark(r rect, count, visible, offset int, thumb ink) {
	if count <= visible || r.h < 20 {
		return
	}
	h := max(15, r.h*visible/count)
	a.c.box(rect{r.right() - 5, r.y + (r.h-h)*offset/(count-visible), 4, h}, thumb, thumb, 2)
}
