package main

import (
	"fmt"
	"path"
	"strings"

	"github.com/HeGuanhao/HShell/internal/remote"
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

func (a *desktop) drawTable(r rect) {
	c, f := &a.c, &a.files
	level := c.clip(r)
	defer c.restore(level)
	c.fill(rect{r.x, r.y, r.w, 28}, panel)
	c.fill(rect{r.x, r.y + 27, r.w, 1}, border)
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
	for i, name := range []string{"文件名", "大小", "类型", "修改时间", "权限", "用户 / 组"} {
		w := widths[i]
		if w == 0 {
			continue
		}
		box := rect{x, r.y, w, 27}
		c.text(box.pad(11, 0), name, 12, normal, label, left)
		c.fill(rect{box.right() - 1, r.y + 7, 1, 13}, border)
		if i == f.sort {
			icon := "ChevronUp"
			if f.desc {
				icon = "ChevronDown"
			}
			c.symbol(rect{x + c.measure(name, 12, normal) + 15, r.y + 7, 13, 13}, icon, blue)
		}
		if a.active.online() {
			a.area("sort"+name, box, "按"+name+"排序", func() {
				if f.sort == i {
					f.desc = !f.desc
				} else {
					f.sort = i
					f.desc = false
				}
				a.filterFiles()
			})
		}
		x += w
	}
	body := rect{r.x, r.y + 28, r.w, r.h - 28}
	if !a.active.online() || len(f.shown) == 0 || f.error != "" {
		msg := "此目录为空"
		switch {
		case !a.active.online():
			msg = "连接服务器后浏览和传输文件"
		case f.error != "":
			msg = f.error + " · 点击打开主目录"
			a.area("file-retry", body, msg, func() { a.loadFiles(".", "go") })
		case f.loading:
			msg = "正在读取目录…"
		case a.value("filter") != "":
			msg = "未找到匹配文件"
		}
		c.text(body.pad(10, 0), msg, 13, normal, dim, center)
		return
	}
	count := max(1, body.h/29)
	f.scroll = clamp(f.scroll, 0, len(f.shown)-count)
	for i := f.scroll; i < min(len(f.shown), f.scroll+count+1); i++ {
		e := f.list.Entries[f.shown[i]]
		y := body.y + (i-f.scroll)*29
		row := rect{r.x, y, r.w, 29}
		id := "entry-" + e.Name
		if f.selected == e.Name {
			c.fill(row, 0xe0eeff)
		} else if a.hot == id {
			c.fill(row, 0xf3f8ff)
		}
		c.fill(rect{r.x, y + 28, r.w, 1}, 0xf0f3f8)
		kind := kinds[e.Kind]
		tint := dim
		size := pretty(e.Size)
		if e.Kind == "dir" {
			tint = amber
			size = "—"
		}
		c.symbol(rect{r.x + 11, y + 6, 17, 17}, fileSymbol(e), tint)
		c.text(rect{r.x + 35, y, widths[0] - 40, 28}, e.Name, 12, normal, textColor, left)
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
			c.text(rect{x + 10, y, w - 12, 28}, s, 12, style, label, left)
			x += w
		}
		z := a.area(id, row.cut(body), e.Name+" · "+kind+" · "+e.Mode+" · "+e.Owner, func() { f.selected = e.Name; a.invalidate() })
		z.twice = func() {
			if !f.loading {
				a.openFile(e)
			}
		}
		z.menu = func() {
			f.selected = e.Name
			a.invalidate()
			if !f.loading {
				a.fileMenu(e)
			}
		}
	}
	a.scrollMark(body, len(f.shown), count, f.scroll)
}
func (a *desktop) drawTransfers(r rect) {
	f, c := &a.files, &a.c
	a.loc.transfers = r
	level := c.clip(r)
	defer c.restore(level)
	c.text(rect{r.x + 15, r.y, r.w - 180, 35}, "本次运行的传输记录", 12, normal, label, left)
	a.link("clear-jobs", rect{r.right() - 131, r.y + 2, 127, 29}, "清除已结束", "Brush", label, func() {
		out := a.transfers[:0]
		for _, j := range a.transfers {
			if j.busy() {
				out = append(out, j)
			}
		}
		clear(a.transfers[len(out):])
		a.transfers = out
		a.invalidate()
	})
	if len(a.transfers) == 0 {
		c.text(r, "暂无传输任务", 13, normal, dim, center)
		return
	}
	body := rect{r.x, r.y + 35, r.w, r.h - 35}
	visible := max(1, body.h/53)
	f.tasksScroll = clamp(f.tasksScroll, 0, len(a.transfers)-visible)
	for i := f.tasksScroll; i < min(len(a.transfers), f.tasksScroll+visible+1); i++ {
		j := a.transfers[i]
		y := body.y + (i-f.tasksScroll)*53
		row := rect{r.x, y, r.w, 53}
		c.fill(rect{r.x, y, r.w, 1}, faint)
		icon, color := "ArrowDown", blue
		if j.Direction == "upload" {
			icon, color = "ArrowUp", green
		}
		c.symbol(rect{r.x + 15, y + 17, 18, 18}, icon, color)
		w := r.w * 39 / 100
		c.text(rect{r.x + 45, y + 3, w - 53, 23}, j.Name, 13, bold, textColor, left)
		c.text(rect{r.x + 45, y + 26, w - 53, 21}, j.host+" · "+j.Remote, 11, normal, dim, left)
		length := r.w * 28 / 100
		c.text(rect{r.x + w, y + 5, length, 23}, pretty(j.Completed)+" / "+pretty(j.Total), 12, normal, label, left)
		bar := rect{r.x + w, y + 33, length, 5}
		c.fill(bar, faint)
		done := clamp(int(float64(j.Completed)*float64(length)/float64(max(1, j.Total))), 0, length)
		var status string
		switch j.State {
		case "done":
			status = "已完成"
			done = length
			color = green
		case "running":
			status = "传输中"
			if j.Total > 0 {
				status = fmt.Sprintf("传输中 · %.0f%%", float64(j.Completed)*100/float64(j.Total))
			}
		case "queued":
			status = "排队中"
		case "failed":
			status = j.Message
			color = red
		case "cancelled":
			status = "已取消"
			color = dim
		}
		c.fill(rect{bar.x, bar.y, done, bar.h}, color)
		c.text(rect{bar.right() + 24, y, r.right() - bar.right() - 69, 52}, status, 12, normal, color, left)
		a.area("job-"+j.ID, row.cut(r), status+" · "+j.Local+" ↔ "+j.Remote, nil)
		if j.busy() {
			a.tool("cancel-"+j.ID, rect{r.right() - 41, y + 12, 28, 28}, "X", "取消传输", red, func() { a.remote.Cancel(j.tab, j.ID) })
		}
	}
	a.scrollMark(body, len(a.transfers), visible, f.tasksScroll)
}
