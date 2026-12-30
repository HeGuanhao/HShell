package main

import (
	"fmt"
	"strings"

	"github.com/HeGuanhao/HShell/internal/remote"
)

func (a *desktop) drawMonitor(r rect) {
	ui := a.panelColors()
	c, t := &a.c, a.active
	c.fill(r, ui.rail)
	level := c.clip(r)
	defer c.restore(level)
	var st *remote.Stats
	msg, host, ip, status := "", "未选择服务器", "—", "未连接"
	color := ui.hint
	if t != nil {
		host, ip = t.p.Name, t.p.Host
		if t.online() {
			status, color = "已连接", ui.green
			if a.prefs.NoMonitor {
				msg = "已暂停监控"
			} else {
				st = t.stats
				msg = t.sampleError
			}
		} else if t.state == "opening" {
			color, status = ui.amber, "连接中"
		}
	}
	const plotHeight = 41
	hidden := a.prefs.HiddenMetrics
	volumeHeight := max(42, 35*lenVolumes(st))
	rowsHeight := max(45, 22*lenProcesses(st))
	height := 9
	if !hidden[metricInfo] {
		height += 44 + 4*22
	}
	if msg != "" {
		height += 24
	}
	if !hidden[metricInfo] || msg != "" {
		height += 14
	}
	meters := 0
	for _, item := range [...]int{metricCPU, metricMemory, metricSwap} {
		if !hidden[item] {
			meters++
		}
	}
	if meters > 0 {
		height += meters*43 + 14
	}
	if !hidden[metricNetwork] {
		height += 35 + 26 + plotHeight + 14
	}
	if !hidden[metricIO] {
		height += 35 + 26 + plotHeight + 14
	}
	if !hidden[metricSpace] {
		height += 35 + volumeHeight + 14
	}
	if !hidden[metricProcesses] {
		height += 57 + rowsHeight
	}
	x, w := r.x+15, r.w-30
	// The header stays reachable while scrolling through large mount lists.
	c.symbol(rect{x, r.y + 14, 16, 16}, "Activity", ui.blue)
	c.text(rect{x + 22, r.y + 5, 64, 34}, "系统监控", 13, bold, ui.text, left)
	if a.floatMonitor == nil {
		a.area("drag-monitor", rect{r.x, r.y, r.w - 66, 40}, "拖出为独立监控窗口", nil)
	}
	if w >= 195 {
		c.dot(x+w-103, r.y+22, 4, color)
	}
	if w >= 185 {
		c.text(rect{x + w - 95, r.y + 5, 46, 34}, status, 12, normal, ui.label, left)
	}
	scope := "仅当前终端"
	if a.prefs.MonitorAll {
		scope = "所有已连接终端"
	}
	a.panelTool("monitor-items", rect{x + w - 50, r.y + 9, 25, 26}, "Settings2", "自定义监控项目 · "+scope, ui.label, a.monitorItems)
	a.detachButton(true, rect{x + w - 24, r.y + 9, 25, 26})
	r.y += 40
	r.h -= 40
	c.clip(r)
	a.monitorScroll = clamp(a.monitorScroll, 0, height-r.h)
	y := r.y - a.monitorScroll
	heading := func(icon, title, detail string) {
		c.symbol(rect{x, y + 9, 16, 16}, icon, ui.blue)
		c.text(rect{x + 23, y, 69, 34}, title, 13, bold, ui.text, left)
		c.text(rect{x + 84, y, w - 84, 34}, detail, 12, normal, ui.dim, right)
		y += 35
	}
	divide := func() { y += 8; c.fill(rect{r.x, y, r.w, 1}, ui.border); y += 6 }
	if !hidden[metricInfo] {
		hr := rect{x, y + 2, w, 33}
		c.box(hr, ui.card, ui.card, 5)
		c.symbol(rect{x + 10, y + 10, 16, 16}, "Server", ui.label)
		c.text(rect{x + 33, y + 2, w - 61, 33}, host, 12, normal, ui.text, left)
		if t != nil && y >= r.y && y < r.bottom()-28 {
			a.panelTool("copy-host", rect{x + w - 29, y + 5, 25, 26}, "Copy", "复制主机地址", ui.label, func() { a.copy(t.p.Host) })
		}
		y += 44
		os, up, load := "—", "—", "—"
		if st != nil {
			os = st.OS
			up = fmt.Sprintf("%d 天 %d 小时 %d 分", st.Uptime/86400, st.Uptime%86400/3600, st.Uptime%3600/60)
			load = st.Load
		}
		for i, v := range []string{ip, os, up, load} {
			c.text(rect{x, y, 54, 22}, []string{"主机地址", "操作系统", "运行时间", "系统负载"}[i], 12, normal, ui.dim, left)
			c.text(rect{x + 56, y, w - 56, 22}, v, 12, normal, ui.text, right)
			y += 22
		}
	}
	if msg != "" {
		q := rect{x, y, w, 24}
		c.text(q, msg, 11, normal, ui.red, left)
		if !a.prefs.NoMonitor {
			a.area("retry-monitor", q.cut(r), msg+" · 点击重试", func() { a.queueSample(1) })
		}
		y += 24
	}
	if !hidden[metricInfo] || msg != "" {
		divide()
	}
	bar := func(p float64, color ink) {
		c.box(rect{x, y, w, 5}, ui.faint, ui.faint, 2)
		if p > 0 {
			c.box(rect{x, y, clamp(int(p*float64(w)), 2, w), 5}, color, color, 2)
		}
		y += 8
	}
	fraction := func(total, free int64) float64 {
		if total <= 0 {
			return 0
		}
		return float64(total-free) / float64(total)
	}
	meter := func(icon, title, desc string, amount float64, color ink) {
		c.symbol(rect{x, y + 6, 15, 15}, icon, ui.label)
		c.text(rect{x + 22, y, 42, 27}, title, 12, normal, ui.text, left)
		c.text(rect{x + 65, y, w - 65, 27}, desc, 12, normal, ui.text, right)
		y += 29
		bar(amount, color)
		y += 6
	}
	cpu, mem, swap, duration, upRate, downRate := "—", "—", "—", "— ms", "— KB/s", "— KB/s"
	var cp, mm, sw float64
	if st != nil {
		if st.CPU >= 0 {
			cp = st.CPU / 100
			cpu = fmt.Sprintf("%.1f%%", st.CPU)
		}
		mm = fraction(st.Memory, st.Available)
		mem = pretty(st.Memory-st.Available) + " / " + pretty(st.Memory)
		sw = fraction(st.Swap, st.SwapFree)
		swap = pretty(st.Swap-st.SwapFree) + " / " + pretty(st.Swap)
		duration = fmt.Sprintf("%d ms", st.Latency)
		if st.NetworkReady {
			upRate, downRate = pretty(st.TX)+"/s", pretty(st.RX)+"/s"
		}
	}
	if !hidden[metricCPU] {
		meter("Cpu", "CPU", cpu, cp, ui.blue)
	}
	if !hidden[metricMemory] {
		meter("MemoryStick", "内存", mem, mm, ui.green)
	}
	if !hidden[metricSwap] {
		meter("Layers3", "交换区", swap, sw, ui.amber)
	}
	if meters > 0 {
		divide()
	}
	plot := func(network bool) {
		title, id, icon, tip, detail := "磁盘 I/O", "disk-io", "ArrowDownUp", "查看每块磁盘的读写速度、等待时间和忙碌比例", "—"
		if network {
			title, id, icon, tip, detail = "网络流量", "network-io", "Network", "查看每张网卡的实时收发、错误和丢包", duration
		}
		var points []rate
		readRate, writeRate := "读 —", "写 —"
		if st != nil {
			if network {
				points = t.traffic
				if st.NetworkLimited {
					detail = "部分网卡"
				}
			} else {
				points = t.diskTraffic
				switch io := st.DiskIO; {
				case st.DiskLimited:
					detail = "部分设备"
				case io.Ready:
					detail = fmt.Sprintf("%d IOPS", io.IOPS)
					readRate = "读 " + pretty(io.Read) + "/s"
					writeRate = "写 " + pretty(io.Write) + "/s"
				case io.Devices > 0 && len(points) > 0:
					detail = "重新采样"
				case io.Devices > 0:
					detail = "采样中"
				default:
					detail = "不可用"
				}
			}
			box := rect{x, y, w, 61 + plotHeight}.cut(r)
			if box.h > 0 {
				a.area(id, box, tip, func() { a.openMetrics(t, network) })
				if a.hot == id {
					c.box(box, ui.hover, ui.hover, 4)
				}
			}
		}
		heading(icon, title, detail)
		if st != nil {
			c.symbol(rect{x + 78, y - 25, 13, 13}, "ChevronRight", ui.blue)
		}
		if network {
			c.symbol(rect{x, y + 3, 15, 15}, "ArrowUp", ui.green)
			c.symbol(rect{x + w/2 + 2, y + 3, 15, 15}, "ArrowDown", ui.blue)
			c.text(rect{x + 19, y, w/2 - 18, 21}, upRate, 12, normal, ui.green, left)
			c.text(rect{x + w/2 + 21, y, w/2 - 20, 21}, downRate, 12, normal, ui.blue, left)
		} else {
			c.text(rect{x, y, w / 2, 21}, readRate, 12, normal, ui.blue, left)
			c.text(rect{x + w/2 + 2, y, w/2 - 2, 21}, writeRate, 12, normal, ui.green, left)
		}
		y += 26
		if y+plotHeight > r.y && y < r.bottom() {
			c.rateChart(rect{x, y, w, plotHeight}, points, ui)
		}
		y += plotHeight
		divide()
	}
	if !hidden[metricNetwork] {
		plot(true)
	}
	if !hidden[metricIO] {
		plot(false)
	}
	if !hidden[metricSpace] {
		heading("HardDrive", "磁盘空间", "可用 / 总量")
		if lenVolumes(st) == 0 {
			c.text(rect{x, y, w, 40}, "暂无磁盘数据", 12, normal, ui.dim, center)
			y += 42
		} else {
			for _, v := range st.Volumes {
				if y >= r.bottom() {
					y += 35
					continue
				}
				if y+35 <= r.y {
					y += 35
					continue
				}
				values := pretty(v.Free) + " / " + pretty(v.Total)
				c.text(rect{x, y, w - c.measure(values, 11, normal) - 5, 22}, v.Path, 12, normal, ui.text, left)
				c.text(rect{x, y, w, 22}, values, 11, normal, ui.label, right)
				color := ui.blue
				if v.Free < v.Total/10 {
					color = ui.red
				}
				y += 23
				bar(fraction(v.Total, v.Free), color)
				y += 4
			}
		}
		divide()
	}
	if !hidden[metricProcesses] {
		a.drawProcesses(rect{x, y, w, 57 + rowsHeight}, r, st)
	}
	a.scrollMark(r, height, r.h, a.monitorScroll, ui.thumb)
}

func (c *canvas) rateChart(r rect, points []rate, ui *panelPalette) {
	for j := 0; j <= 3; j++ {
		for i := 0; i < r.w; i += 6 {
			c.fill(rect{r.x + i, r.y + j*(r.h-5)/3, 3, 1}, ui.border)
		}
	}
	peak := int64(1)
	for _, v := range points {
		peak = max(peak, v.rx, v.tx)
	}
	xy := func(i int, n int64) (int, int) {
		return r.right() - 1 - (len(points)-1-i)*(r.w-1)/(monitorPoints-1), r.bottom() - 6 - int(float64(r.h-9)*float64(n)/float64(peak))
	}
	for i, q := range points {
		if i == 0 || q.breakBefore {
			if i+1 == len(points) || points[i+1].breakBefore {
				x, y := xy(i, q.rx)
				c.dot(x-1, y, 2, ui.blue)
				_, y = xy(i, q.tx)
				c.dot(x-1, y, 2, ui.green)
			}
			continue
		}
		p := points[i-1]
		x1, y1 := xy(i-1, p.rx)
		x2, y2 := xy(i, q.rx)
		c.line(x1, y1, x2, y2, ui.blue)
		x1, y1 = xy(i-1, p.tx)
		x2, y2 = xy(i, q.tx)
		c.line(x1, y1, x2, y2, ui.green)
	}
}

func (a *desktop) drawProcesses(box, clip rect, st *remote.Stats) {
	if box.cut(clip).h == 0 {
		return
	}
	c, ui, t := &a.c, a.panelColors(), a.active
	x, y, w := box.x, box.y, box.w
	c.symbol(rect{x, y + 9, 16, 16}, "ChartNoAxesColumn", ui.blue)
	c.text(rect{x + 23, y, 43, 34}, "进程", 13, bold, ui.text, left)
	query := remote.ProcessQuery{}
	pages, total := 0, 0
	if st != nil {
		query = t.processQuery
		total = st.ProcessTotal
		pages = (total + remote.ProcessesPerPage - 1) / remote.ProcessesPerPage
	}
	request := func(next remote.ProcessQuery) {
		if !t.online() || a.active != t || !a.canSample() {
			return
		}
		t.processQuery = next
		a.queueSample(120)
		a.invalidate()
	}
	if pages > 0 {
		info := fmt.Sprintf("%d / %d", query.Page+1, pages)
		if w >= 207 {
			info = fmt.Sprintf("%d 个  ·  %s", total, info)
		}
		c.text(rect{x + 54, y, w - 106, 34}, info, 11, normal, ui.label, right)
		for i, icon := range [...]string{"ArrowLeft", "ArrowRight"} {
			action := rect{x + w - 49 + i*25, y + 5, 24, 24}
			if action.y < clip.y || action.bottom() > clip.bottom() {
				continue
			}
			next := query
			next.Page += 2*i - 1
			var fn func()
			if next.Page >= 0 && next.Page < pages {
				fn = func() { request(next) }
			}
			id, title := "process-prev", "上一页"
			if i == 1 {
				id, title = "process-next", "下一页"
			}
			a.panelTool(id, action, icon, title+" · 每页最多 10 个进程", ui.label, fn)
		}
	}
	y += 35
	c.fill(rect{x, y, w, 22}, ui.faint)
	c.text(rect{x + 6, y, w - 106, 22}, "名称", 12, normal, ui.label, left)
	for i, title := range [...]string{"CPU", "内存"} {
		col := rect{x + w - 100 + i*50, y, 50, 22}
		id, high, low := "process-cpu", remote.CPUHighest, remote.CPULowest
		if i == 1 {
			id, high, low = "process-memory", remote.MemoryHighest, remote.MemoryLowest
		}
		ink, next, tip := ui.label, high, "按"+title+"降序排列"
		if st != nil && (query.Order == high || query.Order == low) {
			icon := "ChevronDown"
			next, tip = low, "按"+title+"升序排列"
			if query.Order == low {
				icon, next, tip = "ChevronUp", remote.ProcessUnsorted, "取消排序 · 恢复系统进程顺序"
			}
			ink = ui.blue
			c.symbol(rect{col.right() - 16, y + 5, 12, 12}, icon, ink)
		}
		if st != nil && col.cut(clip).h > 0 {
			a.area(id, col.cut(clip), tip, func() { request(remote.ProcessQuery{Order: next}) })
		}
		c.text(rect{col.x, y, 33, 22}, title, 11, normal, ink, right)
	}
	y += 22
	if st == nil || st.ProcessQuery != query || len(st.Processes) == 0 {
		msg := "暂无进程数据"
		if st != nil && st.ProcessQuery != query {
			msg = "正在读取…"
			if t.sampleError != "" {
				msg = "进程刷新失败"
			}
		}
		c.text(rect{x, y, w, 45}, msg, 12, normal, ui.dim, center)
		return
	}
	percent := func(v float64) string { return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "%" }
	for i, p := range st.Processes {
		row := rect{x, y, w, 22}.cut(clip)
		if row.h > 0 {
			id := fmt.Sprintf("process-row-%d", i)
			a.area(id, row, fmt.Sprintf("%s · PID %d · CPU %s · 内存 %s", p.Name, p.PID, percent(p.CPU), percent(p.Memory)), nil)
			c.text(rect{x + 6, y, w - 107, 22}, p.Name, 12, normal, ui.text, left)
			c.text(rect{x + w - 104, y, 53, 22}, percent(p.CPU), 11, normal, ui.text, right)
			c.text(rect{x + w - 48, y, 43, 22}, percent(p.Memory), 11, normal, ui.text, right)
		}
		y += 22
	}
}

func lenVolumes(st *remote.Stats) int {
	if st == nil {
		return 0
	}
	return len(st.Volumes)
}
func lenProcesses(st *remote.Stats) int {
	if st == nil {
		return 0
	}
	return len(st.Processes)
}
