package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

const (
	metricInfo = iota
	metricCPU
	metricMemory
	metricSwap
	metricNetwork
	metricIO
	metricSpace
	metricProcesses
	metricCount
)

type metricTable struct {
	column, top, visible, total int
	desc                        bool
	view                        metricView
}

// Each successful poll replaces the Stats snapshot. The other fields cover
// changes that can happen without a new snapshot, such as hiding a metric.
type metricView struct {
	stats    *remote.Stats
	status   string
	interval int
	dark     bool
}

func (a *desktop) metricView(kind panelKind) metricView {
	t := a.active
	v := metricView{dark: a.prefs.DarkPanels}
	switch {
	case t == nil:
		v.status = "未选择终端"
	case t.state == "opening":
		v.status = "正在连接…"
	case !t.online():
		v.status = "连接已断开"
	case !a.canSample():
		v.status = "监控已暂停"
	case kind == panelNetwork && a.prefs.HiddenMetrics[metricNetwork], kind == panelDisk && a.prefs.HiddenMetrics[metricIO]:
		v.status = "已停止采集此项，可在自定义监控项目中重新开启"
	default:
		v.stats, v.interval = t.stats, a.prefs.sampleInterval(t)
		switch {
		case t.sampleError != "" && t.stats == nil:
			v.status = "采样失败，请检查监控栏中的错误信息"
		case t.sampleError != "":
			v.status = "采样失败，显示上次结果"
		case t.stats == nil:
			v.status = "正在采样…"
		}
	}
	return v
}

func (a *desktop) monitorItems() {
	d := &popup{kind: "monitor-items", title: "自定义监控项目", icon: "Settings2", prefs: a.prefs}
	for i, hidden := range a.prefs.HiddenMetrics {
		d.checkedMetrics[i] = !hidden
	}
	a.display(d, "terminal")
}

func (a *desktop) drawMonitorItems(r rect, d *popup) {
	c := &a.c
	c.text(rect{r.x, r.y, r.w, 22}, "监控范围", 13, bold, textColor, left)
	choice := func(x int, id, icon, title string, all bool) {
		box := rect{x, r.y + 28, r.w/2 - 6, 37}
		bg, edge, fg := white, border, textColor
		if d.prefs.MonitorAll == all {
			bg, edge, fg = pale, blue, blue
		} else if a.hot == id {
			edge = blue
		}
		c.box(box, bg, edge, 6)
		c.symbol(rect{x + 12, box.y + 10, 17, 17}, icon, fg)
		c.text(rect{x + 37, box.y, box.w - 68, box.h}, title, 13, normal, fg, left)
		if d.prefs.MonitorAll == all {
			c.dot(box.right()-18, box.y+18, 8, blue)
			c.symbol(rect{box.right() - 25, box.y + 11, 14, 14}, "Check", white)
		}
		a.area(id, box, title, func() { d.prefs.MonitorAll = all; a.invalidate() })
	}
	choice(r.x, "scope-current", "SquareTerminal", "仅当前终端", false)
	choice(r.x+r.w/2+6, "scope-all", "Layers3", "所有已连接终端", true)
	note := "切换终端时暂停上一终端的采样，减少远端资源占用。"
	if d.prefs.MonitorAll {
		note = "后台终端持续采样，监控栏和明细仍显示当前终端的数据。"
	}
	c.text(rect{r.x, r.y + 70, r.w, 23}, note, 12, normal, label, left)
	c.fill(rect{r.x, r.y + 103, r.w, 1}, border)
	c.text(rect{r.x, r.y + 114, r.w, 22}, "监控项目", 13, bold, textColor, left)
	step := min(34, (r.h-171)/4)
	names := [metricCount]string{"主机与系统信息", "CPU", "内存", "交换区", "网络流量", "磁盘 I/O", "磁盘空间", "进程"}
	for i, name := range names {
		x, y := r.x+i%2*(r.w/2+6), r.y+141+i/2*step
		a.check("metric-"+strconv.Itoa(i), rect{x, y, r.w/2 - 6, step}, name, &d.checkedMetrics[i])
	}
	c.text(rect{r.x, r.bottom() - 29, r.w, 24}, "取消勾选网络、磁盘或进程后，所有终端都会停止采集对应项目。", 12, normal, label, left)
}

func (a *desktop) applyMonitorItems(d *popup) {
	if !slices.Contains(d.checkedMetrics[:], true) {
		a.toast("请至少保留一项，或在偏好设置中关闭监控", true)
		return
	}
	a.prefs.MonitorAll = d.prefs.MonitorAll
	for i, v := range d.checkedMetrics {
		a.prefs.HiddenMetrics[i] = !v
	}
	for _, t := range a.tabs {
		if !d.checkedMetrics[metricIO] {
			t.diskTraffic = nil
		}
		if !d.checkedMetrics[metricNetwork] {
			t.traffic = nil
		}
		if !d.checkedMetrics[metricProcesses] {
			t.processQuery.Page = 0
		}
	}
	a.monitorScroll = 0
	a.dismiss()
	a.queueMonitorRefresh(100)
	a.prefsChanged()
}

func (a *desktop) monitorRequest(t *sessionTab) remote.MonitorRequest {
	h := a.prefs.HiddenMetrics
	return remote.MonitorRequest{ProcessQuery: t.processQuery, SkipNetwork: h[metricNetwork], SkipIO: h[metricIO], SkipSpace: h[metricSpace], SkipProcesses: h[metricProcesses]}
}

func metricPanelKind(network bool) panelKind {
	if network {
		return panelNetwork
	}
	return panelDisk
}

func (a *desktop) openMetrics(t *sessionTab, network bool) {
	if t != a.active || !a.canSample() || a.modal != nil {
		return
	}
	kind := metricPanelKind(network)
	p := a.panels()[kind]
	if p == nil {
		a.createPanel(kind, false)
		return
	}
	// Only a deliberate click brings a table back above the terminal.
	if win.IsWindowVisible(a.hwnd) {
		if win.IsIconic(p.hwnd) {
			win.ShowWindow(p.hwnd, win.SW_SHOWNOACTIVATE)
		}
		win.SetWindowPos(p.hwnd, win.HWND_TOP, 0, 0, 0, 0, win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE|win.SWP_SHOWWINDOW)
	}
}

func (p *floatingPanel) scrollMetrics(delta int) {
	m := &p.metrics
	if top := clamp(m.top+delta, 0, m.total-m.visible); top != m.top {
		m.top = top
		p.invalidate()
	}
}

// Keep raw numbers for sorting. Formatting is only performed for visible rows.
type deviceRow struct {
	name          string
	values        [8]float64
	ready, timing bool
}

func deviceRows(st *remote.Stats, network bool) []deviceRow {
	if st == nil {
		return nil
	}
	if network {
		rows := make([]deviceRow, len(st.Interfaces))
		for i, d := range st.Interfaces {
			rows[i] = deviceRow{d.Name, [8]float64{float64(d.RX), float64(d.TX), d.RXPackets, d.TXPackets, d.RXErrors, d.TXErrors, d.RXDrops, d.TXDrops}, d.Ready, true}
		}
		return rows
	}
	rows := make([]deviceRow, len(st.Disks))
	for i, d := range st.Disks {
		name := d.Name
		if d.Stacked {
			name += " *"
		}
		rows[i] = deviceRow{name, [8]float64{float64(d.Read) / (1 << 20), d.ReadWait, float64(d.Write) / (1 << 20), d.WriteWait, d.Busy, d.ReadOps, d.WriteOps, d.Queue}, d.Ready, d.Timing}
	}
	return rows
}

func (r deviceRow) available(i int) bool {
	return r.ready && (r.timing || (i != 1 && i != 3 && i != 4 && i != 7))
}

func (d *metricTable) sortRows(rows []deviceRow) {
	if d.column == serverOrder {
		return
	}
	slices.SortStableFunc(rows, func(a, b deviceRow) int {
		v := 0
		if d.column == 0 {
			v = compareNames(a.name, b.name)
		} else {
			// Keep unavailable values together at the end in both directions.
			av, bv := a.available(d.column-1), b.available(d.column-1)
			if av != bv {
				if av {
					return -1
				}
				return 1
			}
			if !av {
				return 0
			}
			v = cmp.Compare(a.values[d.column-1], b.values[d.column-1])
		}
		if d.desc {
			return -v
		}
		return v
	})
}

func (a *desktop) drawMetrics(r rect, p *floatingPanel) {
	ui, c := a.panelColors(), &a.c
	m, network := &p.metrics, p.kind == panelNetwork
	m.view = a.metricView(p.kind)
	st := m.view.stats
	title, icon := "磁盘 I/O 明细", "HardDrive"
	columns := [9]string{"设备", "rMB/s", "r_await", "wMB/s", "w_await", "%util", "r/s", "w/s", "aqu-sz"}
	tips := [9]string{"块设备名称", "每秒读取的 MiB", "平均读等待时间，含排队和服务时间（毫秒）", "每秒写入的 MiB", "平均写等待时间，含排队和服务时间（毫秒）", "采样期内有 I/O 的时间占比", "每秒完成的读请求", "每秒完成的写请求", "平均队列长度"}
	foot := "读写为 MiB/s，等待时间为毫秒，%util 为忙碌时间占比。带 * 的映射设备不计入侧栏合计。"
	empty := "未返回磁盘统计，请检查 Linux /sys/block 的访问权限"
	if st != nil && st.DiskLimited {
		foot = "设备数量超过限制，仅显示前 128 块盘，不计算合计。读写为 MiB/s，等待时间为毫秒。"
	}
	if network {
		title, icon = "网卡流量明细", "Network"
		columns = [9]string{"网卡", "接收/s", "发送/s", "收包/s", "发包/s", "收错/s", "发错/s", "收丢/s", "发丢/s"}
		tips = [9]string{"接口名称", "接收字节速率", "发送字节速率", "每秒接收包数", "每秒发送包数", "每秒接收错误数", "每秒发送错误数", "每秒接收丢包数", "每秒发送丢包数"}
		foot = "按 Linux 网卡计数器统计，侧栏合计不含 lo。虚拟网卡可能重复统计流量，不抓包、不解析对端地址。"
		if st != nil && st.NetworkLimited {
			foot = "接口数量过多，仅显示并汇总前 256 张网卡。"
		}
		empty = "未返回网卡统计，请检查 Linux /proc/net/dev 的访问权限"
	}
	if st == nil {
		empty = m.view.status
	}
	rows := deviceRows(st, network)
	m.sortRows(rows)
	c.fill(r, ui.base)
	x, y := r.x+20, r.y+14
	c.symbol(rect{x, y + 4, 18, 18}, icon, ui.blue)
	c.text(rect{x + 27, y, 165, 26}, title, 15, bold, ui.text, left)
	if p.tab != nil {
		label := login(p.tab.p)
		if st != nil {
			status := m.view.status
			if status == "" {
				status = fmt.Sprintf("%d 秒刷新", m.view.interval)
			}
			label += fmt.Sprintf("   ·   %s   ·   %d 项", status, len(rows))
		}
		c.text(rect{x + 195, y, r.w - 235, 26}, label, 12, normal, ui.label, right)
	}
	y += 39
	tableWidth := r.w - 40
	col := (tableWidth - 140) / 8
	nameWidth := tableWidth - col*8
	c.fill(rect{x, y, tableWidth, 32}, ui.faint)
	for i, title := range columns {
		q := rect{x + nameWidth + (i-1)*col, y, col, 32}
		if i == 0 {
			q.x, q.w = x, nameWidth
		}
		id := fmt.Sprintf("device-sort-%d", i)
		tint := ui.label
		if i == m.column || a.hot == id {
			c.fill(q, ui.pale)
			tint = ui.blue
		}
		if a.hot == id {
			foot = title + "  ·  " + tips[i]
		}
		labelBox := q.pad(6, 0)
		if i == m.column {
			labelBox.w -= 11
			arrow := "ChevronUp"
			if m.desc {
				arrow = "ChevronDown"
			}
			c.symbol(rect{q.right() - 15, y + 9, 12, 12}, arrow, ui.blue)
		}
		align := uint32(right)
		if i == 0 {
			align = left
		}
		c.text(labelBox, title, 12, bold, tint, align)
		a.area(id, q, tips[i]+" · 点击切换升序、降序或取消排序", func() {
			switch {
			case m.column != i:
				m.column, m.desc = i, false
			case m.desc:
				m.column, m.desc = serverOrder, false
			default:
				m.desc = true
			}
			m.top = 0
			p.invalidate()
		})
	}
	y += 32
	visible := max(1, (r.bottom()-y-82)/30)
	m.visible, m.total = visible, len(rows)
	m.top = clamp(m.top, 0, len(rows)-visible)
	if len(rows) == 0 {
		c.text(rect{x, y, tableWidth, visible * 30}, empty, 13, normal, ui.label, center)
	}
	for i := m.top; i < min(m.top+visible, len(rows)); i++ {
		row := rows[i]
		line := rect{x, y + (i-m.top)*30, tableWidth, 30}
		id := fmt.Sprintf("device-%d", i)
		if a.hot == id {
			c.fill(line, ui.hover)
		}
		c.fill(rect{x, line.bottom() - 1, tableWidth, 1}, ui.line)
		c.text(rect{x + 6, line.y, nameWidth - 10, 30}, row.name, 12, mono, ui.text, left)
		a.area(id, line, row.name, nil)
		for j, n := range row.values {
			tint := ui.text
			text := "—"
			if row.available(j) {
				text = fmt.Sprintf("%.2f", n)
				if network && j < 2 {
					text = pretty(int64(n))
				}
				if j == 0 {
					tint = ui.blue
				}
				if (network && j == 1) || (!network && j == 2) {
					tint = ui.green
				}
				if network && j >= 4 && n > 0 {
					tint = ui.amber
				}
			}
			c.text(rect{x + nameWidth + j*col + 2, line.y, col - 8, 30}, text, 12, mono, tint, right)
		}
	}
	a.scrollMark(rect{x + tableWidth, y, 12, visible * 30}, len(rows), visible, m.top, ui.thumb)
	bottom := r.bottom() - 68
	c.text(rect{x, bottom, tableWidth, 22}, foot, 12, normal, ui.label, left)
	c.text(rect{x, bottom + 26, tableWidth - 205, 26}, "点击列头排序，再次点击反向，第三次取消。横线表示正在采样或数据不可用。", 12, normal, ui.dim, left)
	if len(rows) > visible {
		c.text(rect{r.right() - 215, bottom + 26, 122, 26}, fmt.Sprintf("%d–%d / %d", m.top+1, min(m.top+visible, len(rows)), len(rows)), 12, normal, ui.label, right)
		for i, key := range []string{"ArrowLeft", "ArrowRight"} {
			delta := (2*i - 1) * visible
			var fn func()
			if clamp(m.top+delta, 0, len(rows)-visible) != m.top {
				fn = func() { p.scrollMetrics(delta) }
			}
			a.panelTool("device-"+key, rect{r.right() - 80 + i*31, bottom + 25, 28, 28}, key, []string{"上一页", "下一页"}[i], ui.label, fn)
		}
	}
}
