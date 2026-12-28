package main

import (
	"fmt"
	"strconv"
)

func (a *desktop) drawManager(r rect) {
	c, d := &a.c, a.modal
	picking := d.kind == "open-tab"
	action, hint := "新建连接", "双击记录即可连接"
	columns := []string{"连接名称", "登录地址", "最近连接", "操作"}
	if picking {
		action, hint = "配置新地址", "单击记录在新标签中连接"
		columns = []string{"已保存的连接", "登录地址", "最近连接 ↓"}
	}
	x, y, w := r.x+20, r.y+63, r.w-40
	c.box(rect{x, y, 327, 34}, white, border, 5)
	c.symbol(rect{x + 10, y + 9, 16, 16}, "Search", dim)
	a.field("lookup", rect{x + 35, y + 7, 284, 21}, d.lookup, "查找名称、主机、用户名或分组", textColor, white, normal, 13, false)
	a.button("new-row", rect{x + w - 111, y, 111, 34}, action, "Plus", true, a.newConnection)
	y += 47
	c.fill(rect{r.x + 1, y, r.w - 2, 33}, panel)
	for i, v := range columns {
		q := []int{0, 223, 487, 643}[i]
		c.text(rect{x + q, y, 130, 33}, v, 12, normal, dim, left)
	}
	y += 33
	box := rect{x, y, w, r.bottom() - y - 42}
	a.loc.book = box
	count := max(1, box.h/53)
	matches := a.filteredProfiles()
	d.top = clamp(d.top, 0, len(matches)-count)
	if len(matches) == 0 {
		msg := "没有匹配的连接记录"
		if len(a.profiles) == 0 {
			msg = "还没有连接记录，点击右上角新建连接"
		}
		c.text(box, msg, 13, normal, dim, center)
	}
	for i := d.top; i < min(d.top+count, len(matches)); i++ {
		p := matches[i]
		id := "profile-" + p.ID
		row := rect{r.x + 1, y, r.w - 2, 53}
		if id == a.hot || i == d.top && a.value("lookup") != "" {
			c.fill(row, 0xf1f7ff)
		}
		c.fill(rect{row.x, row.bottom() - 1, row.w, 1}, faint)
		c.symbol(rect{x + 1, y + 18, 18, 18}, "Server", blue)
		n := row.h
		if p.Group != "" {
			n = 34
			c.text(rect{x + 28, y + 26, 179, 20}, p.Group, 11, normal, dim, left)
		}
		c.text(rect{x + 28, y, 179, n}, p.Name, 13, bold, textColor, left)
		c.text(rect{x + 223, y, 252, 53}, login(p), 13, mono, label, left)
		last := when(p.LastUsed)
		if p.LastUsed == 0 {
			last = "尚未连接"
		}
		c.text(rect{x + 487, y, 141, 53}, last, 12, normal, label, left)
		launch := func() { a.connect(p, "", nil) }
		z := a.area(id, row, login(p), nil)
		z.twice = launch
		if picking {
			z.click = launch
			c.symbol(rect{x + w - 18, y + 18, 16, 16}, "ArrowRight", blue)
		} else {
			z.menu = func() { a.profileMenu(p) }
			a.link(id+"-go", rect{x + 636, y + 11, 49, 31}, "连接", "", blue, launch)
			a.tool(id+"-edit", rect{x + 688, y + 12, 30, 30}, "SquarePen", "编辑连接", label, func() { a.editor(p, nil) })
			a.tool(id+"-delete", rect{x + 727, y + 12, 30, 30}, "Trash2", "删除记录", red, func() { a.deleteProfile(p) })
		}
		y += 53
	}
	a.scrollMark(rect{box.x, box.y, box.w + 17, box.h}, len(matches), count, d.top, lightPanels.thumb)
	c.fill(rect{r.x + 1, r.bottom() - 42, r.w - 2, 1}, border)
	c.text(rect{x, r.bottom() - 41, w, 40}, fmt.Sprintf("%d 条连接记录   ·   %s     Enter 连接首条结果", len(a.profiles), hint), 12, normal, dim, left)
}
func (a *desktop) drawSettings(r rect) {
	c, d := &a.c, a.modal
	p := &d.prefs
	x, y, w := r.x, r.y, (r.w-16)/2
	c.text(rect{x, y, w + 60, 21}, "终端外观", 12, normal, label, left)
	c.text(rect{x, y + 22, r.w - 159, 31}, fontChoices[p.Face].name+"  ·  "+strconv.Itoa(p.Font)+" px  ·  "+schemes[p.Theme].name, 13, normal, textColor, left)
	a.button("settings-appearance", rect{r.right() - 149, y + 12, 149, 33}, "字体、背景与着色…", "", false, func() { a.appearanceDialog(false) })
	combo := func(x, y int, id, title, unit string, values []int, target *int) {
		list := make([]string, len(values))
		for i, v := range values {
			list[i] = strconv.Itoa(v) + unit
		}
		a.selectBox(rect{x, y, w, 56}, id, title, strconv.Itoa(*target)+unit, list, func(i int) { *target = values[i] })
	}
	y += 68
	combo(x, y, "history", "每个会话保留的滚动行数", " 行", []int{500, 1000, 2000, 3000, 5000}, &p.Scrollback)
	intervals := [...]int{4, 3, 4, 5, 10, 15, 30, 60}
	options := make([]string, len(intervals))
	for i, v := range intervals {
		options[i] = strconv.Itoa(v) + " 秒"
	}
	options[0] = "自动（4 / 10 / 15 秒）"
	value := strconv.Itoa(p.Interval) + " 秒"
	if p.adaptiveMonitor() {
		value = options[0]
	}
	a.selectBox(rect{x + w + 16, y, w, 56}, "interval", "监控间隔", value, options, func(i int) { p.Interval = intervals[i]; p.FixedInterval = i != 0 })
	y += 70
	a.check("disable-monitor", rect{x, y, w, 25}, "关闭 Linux 系统监控", &p.NoMonitor)
	a.check("show-line-numbers", rect{x + w + 16, y, w, 25}, "显示终端行号", &p.LineNumbers)
	y += 35
	a.check("manual-copy", rect{x, y, r.w, 25}, "拖选时保留原剪贴板，双击和三击仍自动复制", &p.ManualCopy)
	y += 36
	idle := "永不自动断开"
	if p.IdleMinutes > 0 {
		idle = strconv.Itoa(p.IdleMinutes) + " 分钟无输入后断开"
	}
	c.text(rect{x, y, 113, 34}, "全局会话超时", 13, bold, textColor, left)
	a.button("idle-settings", rect{x + 120, y, r.w - 120, 34}, idle+"…", "Clock3", false, a.idleDialog)
	y += 52
	c.box(rect{x, y, r.w, 70}, pale, pale, 5)
	for i, line := range []string{
		"仅在内存中保留当前数据和最近 30 个网络、磁盘 I/O 采样点。",
		"隐藏监控栏、最小化或收进托盘后暂停采样，文件传输仍会继续。",
		"自动间隔会在采样变慢、设备或进程较多时延长，负载下降后恢复。",
	} {
		c.text(rect{x + 10, y + 5 + i*20, r.w - 20, 20}, line, 12, normal, label, left)
	}
}
func (a *desktop) drawShortcuts(r rect) {
	c := &a.c
	columns := [][][2]string{
		{
			{"终端与查找", ""},
			{"复制选词 / 整行", "双击 / 三击"},
			{"按列选择 / 扩展选区", "Alt 拖选 / Shift 单击"},
			{"粘贴选区或剪贴板", "右键"},
			{"粘贴剪贴板", "Ctrl+V / Shift+Insert"},
			{"打开本地菜单", "Shift+右键"},
			{"复制 / 无选区时中断", "Ctrl+C"},
			{"查找并高亮", "Ctrl+Shift+F"},
			{"下一处 / 上一处", "F3 / Shift+F3"},
			{"命令输入栏", ""},
			{"聚焦输入栏", "Ctrl+Shift+L"},
			{"快捷命令与模板", "Ctrl+Shift+K"},
			{"上一条 / 下一条", "↑ / ↓"},
			{"发送命令 / 返回终端", "Enter / Esc"},
		},
		{
			{"连接与标签", ""},
			{"新建连接 / 连接管理", "Ctrl+Shift+N / O"},
			{"断开、重连与重连所有", "悬停 / 右键标签"},
			{"正向 / 反向切换标签", "Ctrl+[Shift+]Tab"},
			{"关闭当前标签", "Ctrl+Shift+W"},
			{"视图与文件", ""},
			{"增大、减小、恢复字号", "Ctrl + 加号 / 减号 / 0"},
			{"多选下载 / 全选文件", "Ctrl 或 Shift / Ctrl+A"},
			{"填入路径到命令栏", "Ctrl+Enter"},
			{"打开目录或下载文件", "双击 / Enter"},
			{"预览 / 编辑 / 保存", "F3 / F4 / Ctrl+S"},
			{"复制文件名 / 路径", "Ctrl+C / Ctrl+Shift+C"},
			{"上级目录 / 编辑路径", "Backspace / Ctrl+L"},
			{"刷新 / 重命名 / 删除文件", "F5 / F2 / Del"},
		},
	}
	for i, list := range columns {
		w := (r.w - 35) / 2
		x, y := r.x+i*(w+35), r.y
		for _, row := range list {
			if row[1] == "" {
				c.text(rect{x, y, w, 31}, row[0], 13, bold, blue, left)
				y += 31
				continue
			}
			c.text(rect{x, y, 178, 25}, row[0], 12, normal, label, left)
			c.text(rect{x + 148, y, w - 149, 25}, row[1], 13, mono, textColor, right)
			c.fill(rect{x, y + 24, w, 1}, faint)
			y += 25
		}
	}
}
