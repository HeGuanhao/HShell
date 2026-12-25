package main

import (
	"fmt"
	"strings"

	"github.com/HeGuanhao/HShell/internal/remote"
)

func (a *desktop) drawMonitor(r rect) {
	c, t := &a.c, a.active
	c.fill(r, rail)
	level := c.clip(r)
	defer c.restore(level)
	var st *remote.Stats
	msg, host, ip, status := "", "未选择服务器", "—", "未连接"
	color := hint
	if t != nil {
		host, ip = t.p.Name, t.p.Host
		if t.online() {
			status, color = "已连接", green
			if a.prefs.NoMonitor {
				msg = "已暂停监控"
			} else {
				st = t.stats
				msg = t.sampleError
			}
		} else if t.state == "opening" {
			color, status = amber, "连接中"
		}
	}
	height := 430 + max(44, 34*lenVolumes(st)) + max(46, 22*lenProcesses(st)) + 102
	a.monitorScroll = clamp(a.monitorScroll, 0, height-r.h+42)
	y := r.y + 5 - a.monitorScroll
	x, w := r.x+16, r.w-32
	heading := func(icon, title, detail string) {
		c.symbol(rect{x, y + 9, 16, 16}, icon, blue)
		c.text(rect{x + 23, y, w - 21, 34}, title, 13, bold, textColor, left)
		c.text(rect{x + 83, y, w - 83, 34}, detail, 12, normal, dim, right)
		y += 35
	}
	divide := func() { y += 8; c.fill(rect{0, y, r.w, 1}, border); y += 6 }
	heading("Activity", "系统监控", status)
	c.dot(x+w-43, y-18, 4, color)
	hr := rect{x, y + 2, w, 33}
	c.box(hr, 0xebf1f8, 0xebf1f8, 5)
	c.symbol(rect{x + 10, y + 10, 16, 16}, "Server", label)
	c.text(rect{x + 33, y + 2, w - 61, 33}, host, 12, normal, textColor, left)
	if t != nil && y >= r.y && y < r.bottom()-28 {
		a.tool("copy-host", rect{x + w - 29, y + 5, 25, 26}, "Copy", "复制主机地址", label, func() { a.copy(t.p.Host) })
	}
	y += 44
	os, up, load := "—", "—", "—"
	if st != nil {
		os = st.OS
		up = fmt.Sprintf("%d 天 %d 小时 %d 分", st.Uptime/86400, st.Uptime%86400/3600, st.Uptime%3600/60)
		load = st.Load
	}
	for i, v := range []string{ip, os, up, load} {
		c.text(rect{x, y, 54, 22}, []string{"主机地址", "操作系统", "运行时间", "系统负载"}[i], 12, normal, dim, left)
		c.text(rect{x + 56, y, w - 56, 22}, v, 12, normal, textColor, right)
		y += 22
	}
	if msg != "" {
		q := rect{x, y, w, 24}
		c.text(q, msg, 11, normal, red, left)
		if !a.prefs.NoMonitor {
			a.area("retry-monitor", q.cut(r), msg+" · 点击重试", func() { a.queueSample(1) })
		}
		y += 24
	}
	divide()
	bar := func(p float64, color ink) {
		c.box(rect{x, y, w, 5}, faint, faint, 2)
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
		c.symbol(rect{x, y + 6, 15, 15}, icon, label)
		c.text(rect{x + 22, y, 42, 27}, title, 12, normal, textColor, left)
		c.text(rect{x + 65, y, w - 65, 27}, desc, 12, normal, textColor, right)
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
		upRate, downRate = pretty(st.TX)+"/s", pretty(st.RX)+"/s"
	}
	meter("Cpu", "CPU", cpu, cp, blue)
	meter("MemoryStick", "内存", mem, mm, green)
	meter("Layers3", "交换区", swap, sw, amber)
	divide()
	heading("Network", "网络流量", duration)
	c.symbol(rect{x, y + 3, 15, 15}, "ArrowUp", green)
	c.symbol(rect{x + w/2 + 2, y + 3, 15, 15}, "ArrowDown", blue)
	c.text(rect{x + 19, y, w/2 - 15, 21}, upRate, 12, normal, green, left)
	c.text(rect{x + w/2 + 21, y, w/2 - 20, 21}, downRate, 12, normal, blue, left)
	y += 29
	for j := 0; j <= 3; j++ {
		for i := 0; i < w; i += 6 {
			c.fill(rect{x + i, y + j*17, 3, 1}, border)
		}
	}
	if st != nil {
		peak := int64(1)
		for _, v := range t.traffic {
			peak = max(peak, v.rx, v.tx)
		}
		xy := func(i int, n int64) (int, int) {
			return x + w - 1 - (len(t.traffic)-i-1)*w/29, y + 50 - int(46*float64(n)/float64(peak))
		}
		for i := 1; i < len(t.traffic); i++ {
			p, q := t.traffic[i-1], t.traffic[i]
			x1, y1 := xy(i-1, p.rx)
			x2, y2 := xy(i, q.rx)
			c.line(x1, y1, x2, y2, blue)
			x1, y1 = xy(i-1, p.tx)
			x2, y2 = xy(i, q.tx)
			c.line(x1, y1, x2, y2, green)
		}
	}
	y += 55
	divide()
	heading("HardDrive", "磁盘空间", "可用 / 总量")
	if lenVolumes(st) == 0 {
		c.text(rect{x, y, w, 40}, "暂无磁盘数据", 12, normal, dim, center)
		y += 42
	} else {
		for _, v := range st.Volumes {
			values := pretty(v.Free) + " / " + pretty(v.Total)
			c.text(rect{x, y, w - c.measure(values, 11, normal) - 5, 22}, v.Path, 12, normal, textColor, left)
			c.text(rect{x, y, w, 22}, values, 11, normal, label, right)
			color := blue
			if v.Free < v.Total/10 {
				color = red
			}
			y += 23
			bar(fraction(v.Total, v.Free), color)
			y += 4
		}
	}
	divide()
	heading("ChartNoAxesColumn", "进程", "")
	row := func(name, cpu, mem string, fg ink) {
		c.text(rect{x + 6, y, w - 99, 22}, name, 12, normal, fg, left)
		c.text(rect{x + w - 97, y, 43, 22}, cpu, 11, normal, fg, right)
		c.text(rect{x + w - 48, y, 43, 22}, mem, 11, normal, fg, right)
		y += 22
	}
	c.fill(rect{x, y, w, 22}, faint)
	row("名称", "CPU", "内存", dim)
	if lenProcesses(st) == 0 {
		c.text(rect{x, y, w, 45}, "暂无进程数据", 12, normal, dim, center)
	} else {
		percent := func(v float64) string { return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "%" }
		for _, p := range st.Processes {
			row(p.Name, percent(p.CPU), percent(p.Memory), textColor)
		}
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
