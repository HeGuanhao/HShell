package main

import (
	"fmt"
	"path"
	"strings"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

func fileSymbol(e remote.Entry) string {
	if e.Kind == "dir" {
		return "Folder"
	}
	if e.Kind == "link" {
		return "FileSymlink"
	}
	switch strings.ToLower(path.Ext(e.Name)) {
	case ".txt", ".log", ".md", ".csv":
		return "FileText"
	case ".tgz", ".gz", ".zip", ".tar", ".xz", ".bz2":
		return "FileArchive"
	case ".yml", ".yaml", ".go", ".json", ".sh", ".py", ".xml", ".ini", ".js", ".ts":
		return "FileCode"
	case ".png", ".webp", ".jpg", ".svg":
		return "FileImage"
	}
	return "File"
}

var kinds = map[string]string{"dir": "文件夹", "link": "符号链接", "file": "文件", "special": "特殊文件"}

var fileColumns = []string{"文件名", "大小", "类型", "修改时间", "权限", "用户 / 组"}

func fileType(e remote.Entry) string {
	if e.Kind != "file" {
		return kinds[e.Kind]
	}
	ext := path.Ext(e.Name)
	if ext == e.Name || len(ext) < 2 || len(ext) > 10 {
		return "文件"
	}
	switch strings.ToLower(ext) {
	case ".txt":
		return "文本文档"
	case ".conf", ".cfg", ".ini":
		return "配置文件"
	case ".log":
		return "日志文件"
	case ".yaml", ".yml":
		return "YAML 文件"
	case ".sh":
		return "Shell 脚本"
	case ".py":
		return "Python 脚本"
	}
	return strings.ToUpper(ext[1:]) + " 文件"
}

// Compare digit runs by length and value, without integer overflow or a
// lower-case allocation on every comparison (e.g. app-2 before app-10).
func compareNames(a, b string) int {
	originalA, originalB := a, b
	for len(a) > 0 && len(b) > 0 {
		x, y := a[0], b[0]
		if x >= '0' && x <= '9' && y >= '0' && y <= '9' {
			i, j := 1, 1
			for i < len(a) && a[i] >= '0' && a[i] <= '9' {
				i++
			}
			for j < len(b) && b[j] >= '0' && b[j] <= '9' {
				j++
			}
			p, q := strings.TrimLeft(a[:i], "0"), strings.TrimLeft(b[:j], "0")
			if len(p) != len(q) {
				return len(p) - len(q)
			}
			if n := strings.Compare(p, q); n != 0 {
				return n
			}
			a, b = a[i:], b[j:]
			continue
		}
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return int(x) - int(y)
		}
		a, b = a[1:], b[1:]
	}
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(originalA, originalB)
}

func (a *desktop) drawTable(r rect) {
	ui := a.panelColors()
	c, f := &a.c, &a.files
	level := c.clip(r)
	defer c.restore(level)
	c.fill(rect{r.x, r.y, r.w, 28}, ui.panel)
	c.fill(rect{r.x, r.y + 27, r.w, 1}, ui.border)
	widths := []int{0, 93, 87, 156, 116, 115}
	if r.w < 880 {
		widths = []int{0, 73, 68, 132, 93, 0}
	}
	if r.w < 625 {
		widths = []int{0, 72, 65, 128, 0, 0}
	}
	if r.w < 440 {
		widths = []int{0, 71, 0, 127, 0, 0}
	}
	if r.w < 330 {
		widths = []int{0, 71, 0, 0, 0, 0}
	}
	widths[0] = r.w
	for _, n := range widths[1:] {
		widths[0] -= n
	}
	x := r.x
	for i, name := range fileColumns {
		w := widths[i]
		if w == 0 {
			continue
		}
		box := rect{x, r.y, w, 27}
		tint := ui.label
		if i == f.sort {
			tint = ui.blue
			c.fill(box, ui.pale)
		}
		c.text(box.pad(11, 0), name, 12, normal, tint, left)
		c.fill(rect{box.right() - 1, r.y + 7, 1, 13}, ui.border)
		if i == f.sort {
			icon := "ChevronUp"
			if f.desc {
				icon = "ChevronDown"
			}
			c.symbol(rect{x + c.measure(name, 12, normal) + 15, r.y + 7, 13, 13}, icon, ui.blue)
		}
		if a.active.online() {
			column, desc, tip := i, false, "按"+name+"升序排列"
			if f.sort == i {
				if f.desc {
					column, tip = serverOrder, "取消排序 · 恢复服务器返回顺序"
				} else {
					desc, tip = true, "按"+name+"降序排列"
				}
			}
			a.area("sort"+name, box, tip, func() { a.sortFiles(column, desc) }).menu = func() { a.menu(a.sortChoices()...) }
		}
		x += w
	}
	body := rect{r.x, r.y + 28, r.w, r.h - 28}
	if a.active.online() && f.list.Path != "" && !f.loading {
		a.area("files-blank", body, "", func() { f.clearPicked(); a.invalidate() }).menu = func() {
			f.clearPicked()
			a.invalidate()
			a.fileMenu(remote.Entry{})
		}
	}
	if !a.active.online() || len(f.shown) == 0 || f.error != "" {
		msg := "此目录为空"
		switch {
		case !a.active.online():
			msg = "连接服务器后浏览和传输文件"
		case f.error != "":
			msg = f.error + " · 点击打开主目录"
			a.area("file-retry", body, msg, func() { a.loadFiles(".", "go") })
		case f.loading || f.filtering:
			msg = "正在读取目录…"
		case a.value("filter") != "":
			msg = "未找到匹配文件"
		}
		c.text(body.pad(10, 0), msg, 13, normal, ui.dim, center)
		return
	}
	count := max(1, body.h/29)
	f.scroll = clamp(f.scroll, 0, len(f.shown)-count)
	for i := f.scroll; i < min(len(f.shown), f.scroll+count+1); i++ {
		e := f.list.Entries[f.shown[i]]
		y := body.y + (i-f.scroll)*29
		row := rect{r.x, y, r.w, 29}
		id := "entry-" + e.Name
		if f.selected == e.Name || f.multi[i] {
			c.fill(row, ui.selected)
		} else if a.hot == id {
			c.fill(row, ui.hover)
		}
		c.fill(rect{r.x, y + 28, r.w, 1}, ui.line)
		kind := fileType(e)
		tint := ui.dim
		size := pretty(e.Size)
		if e.Kind == "dir" {
			tint = ui.amber
			size = "—"
		}
		c.symbol(rect{r.x + 11, y + 6, 17, 17}, fileSymbol(e), tint)
		c.text(rect{r.x + 35, y, widths[0] - 40, 28}, e.Name, 12, normal, ui.text, left)
		x = r.x + widths[0]
		for j, s := range []string{size, kind, when(e.Modified), e.Mode, e.Owner} {
			w := widths[j+1]
			if w == 0 {
				continue
			}
			style := normal
			if j == 3 {
				style = mono
			}
			c.text(rect{x + 10, y, w - 12, 28}, s, 12, style, ui.label, left)
			x += w
		}
		tip := e.Name + " · " + kind + " · " + e.Mode + " · " + e.Owner
		if e.Kind == "file" {
			tip += " · Ctrl 或 Shift 多选下载"
		}
		current := func() bool { return !f.loading && !f.filtering && i < len(f.shown) && f.list.Entries[f.shown[i]] == e }
		z := a.area(id, row.cut(body), tip, func() {
			if current() {
				a.selectFileRow(i, keyDown(win.VK_CONTROL), keyDown(win.VK_SHIFT))
			}
		})
		z.twice = func() {
			if current() && !keyDown(win.VK_CONTROL) && !keyDown(win.VK_SHIFT) {
				a.selectFileRow(i, false, false)
				a.openFile(e)
			}
		}
		z.menu = func() {
			if current() {
				if !f.multi[i] {
					a.selectFileRow(i, false, false)
				}
				a.fileMenu(e)
			}
		}
	}
	a.scrollMark(body, len(f.shown), count, f.scroll, ui.thumb)
}
func transferEstimate(j remote.Transfer) string {
	if j.BytesPerSecond <= 0 {
		return ""
	}
	rate := pretty(j.BytesPerSecond) + "/s"
	if j.State == "done" {
		return "平均 " + rate
	}
	if j.State != "running" || j.Step != "" && j.CheckTotal == 0 && !j.Folder {
		return ""
	}
	done, total := transferAmount(j)
	if total <= done {
		return rate
	}
	s := (total-done-1)/j.BytesPerSecond + 1
	var eta string
	switch {
	case s < 60:
		eta = fmt.Sprintf("%d 秒", s)
	case s < 3600:
		eta = fmt.Sprintf("%d 分 %02d 秒", s/60, s%60)
	case s < 86400:
		eta = fmt.Sprintf("%d 小时 %02d 分", s/3600, s%3600/60)
	default:
		eta = fmt.Sprintf("%d 天", s/86400)
	}
	return rate + " · 约剩 " + eta
}
func (a *desktop) drawTransfers(r rect) {
	ui := a.panelColors()
	f, c := &a.files, &a.c
	a.loc.transfers = r
	level := c.clip(r)
	defer c.restore(level)
	running, queued := 0, 0
	for _, j := range a.transfers {
		switch j.State {
		case "running":
			running++
		case "queued":
			queued++
		}
	}
	title := "传输任务与可恢复的断点"
	if running+queued > 0 {
		title = fmt.Sprintf("传输中 %d　排队 %d　并发上限 %d", running, queued, a.prefs.TransferLimit)
	}
	c.text(rect{r.x + 15, r.y, r.w - 180, 35}, title, 12, normal, ui.label, left)
	a.panelLink("clear-jobs", rect{r.right() - 131, r.y + 2, 127, 29}, "清除已结束", "Brush", ui.label, func() {
		out := a.transfers[:0]
		for _, j := range a.transfers {
			if j.busy() || j.Persisted {
				out = append(out, j)
			}
		}
		clear(a.transfers[len(out):])
		a.transfers = out
		a.invalidate()
	})
	if len(a.transfers) == 0 {
		c.text(r, "暂无传输任务", 13, normal, ui.dim, center)
		return
	}
	body := rect{r.x, r.y + 35, r.w, r.h - 35}
	visible := max(1, body.h/53)
	f.tasksScroll = clamp(f.tasksScroll, 0, len(a.transfers)-visible)
	for i := f.tasksScroll; i < min(len(a.transfers), f.tasksScroll+visible+1); i++ {
		j := a.transfers[i]
		y := body.y + (i-f.tasksScroll)*53
		row := rect{r.x, y, r.w, 53}
		c.fill(rect{r.x, y, r.w, 1}, ui.faint)
		icon, color := "ArrowDown", ui.blue
		if j.Direction == "upload" {
			icon, color = "ArrowUp", ui.green
		}
		if j.Direction == "archive" {
			icon = "FileArchive"
		}
		if j.Folder {
			icon = "FolderUp"
			if j.Direction == "download" {
				icon = "FolderDown"
			}
		}
		c.symbol(rect{r.x + 15, y + 17, 18, 18}, icon, color)
		w := r.w * 34 / 100
		c.text(rect{r.x + 45, y + 3, w - 53, 23}, j.Name, 13, bold, ui.text, left)
		source, detail := a.transferSource(j)
		c.text(rect{r.x + 45, y + 26, w - 53, 21}, source+" · "+j.Remote, 11, normal, ui.dim, left)
		length := r.w * 23 / 100
		completed, total := transferAmount(j.Transfer)
		amount := pretty(completed) + " / " + pretty(total)
		if j.Direction == "archive" {
			amount = "已打包 " + pretty(j.Completed)
		} else if total == 0 && j.busy() {
			amount = "—"
		}
		c.text(rect{r.x + w, y + 5, length, 23}, amount, 12, normal, ui.label, left)
		bar := rect{r.x + w, y + 33, length, 5}
		c.fill(bar, ui.faint)
		done := 0
		if total > 0 && completed > 0 {
			done = clamp(int(float64(completed)*float64(length)/float64(total)), 1, length)
		}
		var status string
		switch j.State {
		case "done":
			status = "已完成 · 100%"
			if j.Message != "" {
				status += " · " + j.Message
			}
			done = length
			color = ui.green
		case "running":
			status = transferStage(j.Transfer)
			if pct := transferPercent(completed, total); pct != "" {
				status = pct + "  ·  " + status
			}
		case "queued":
			status = "排队中"
		case "paused":
			status = "已暂停"
			color = ui.label
		case "unknown":
			status = "提交待核对"
			color = ui.red
		case "failed", "cleanup":
			status = j.Message
			color = ui.red
		case "cancelled":
			status = "已取消"
			if j.Folder && j.Message != "" {
				status = j.Message
			}
			color = ui.dim
		}
		if j.Step != "" && j.State != "running" {
			status = j.Step
		}
		c.fill(rect{bar.x, bar.y, done, bar.h}, color)
		tip := status
		if j.Folder {
			tip += " · 文件夹任务不支持断点续传"
		}
		box := rect{bar.right() + 18, y, r.right() - bar.right() - 116, 52}
		if estimate := transferEstimate(j.Transfer); estimate != "" {
			tip += " · " + estimate
			box.y, box.h = y+3, 23
			c.text(rect{box.x, y + 26, box.w, 21}, estimate, 12, normal, ui.label, left)
		}
		c.text(box, status, 12, normal, color, left)
		if j.Message != "" && tip != j.Message {
			tip += " · " + j.Message
		}
		a.area("job-"+j.ID, row.cut(r), detail+" · "+tip+" · "+j.Local+" ↔ "+j.Remote, nil)
		action := rect{r.right() - 90, y + 12, 46, 28}
		cancel := rect{r.right() - 41, y + 12, 28, 28}
		if j.busy() && j.Step != "等待清理" && j.Step != "安全提交" && j.Step != "提交完整文件夹" {
			if j.Direction != "archive" && !j.Folder {
				a.panelLink("pause-"+j.ID, action, "暂停", "", ui.blue, func() { go a.remote.Pause(j.tab, j.ID) })
			}
			a.panelTool("cancel-"+j.ID, cancel, "X", "取消传输并清理断点", ui.red, func() {
				if !j.Persisted || a.confirm("取消传输", "取消「"+j.Name+"」并清理断点？若想稍后继续，请选择暂停。") {
					go a.remote.Cancel(j.tab, j.ID)
				}
			})
		} else if j.State == "cleanup" && j.Persisted {
			a.panelLink("discard-"+j.ID, action, "清理", "", ui.red, func() { a.retryTransfer(j, true) })
		} else if j.CanResume() {
			title := "继续"
			if j.State == "failed" {
				title = "重试"
			}
			if j.State == "unknown" {
				title = "核验"
			}
			a.panelLink("resume-"+j.ID, action, title, "", ui.blue, func() { a.retryTransfer(j, false) })
			if j.Persisted {
				a.panelTool("discard-"+j.ID, cancel, "Trash2", "取消并清理临时文件", ui.red, func() { a.retryTransfer(j, true) })
			}
		}
	}
	a.scrollMark(body, len(a.transfers), visible, f.tasksScroll, ui.thumb)
}
