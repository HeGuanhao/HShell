package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

const (
	defaultIdleMinutes = 30
	maxIdleMinutes     = remote.MaxIdleMinutes
	cmdIdleBase        = 2700
	cmdParallelBase    = 2750
)

var idleMinutes = []int{1, 5, 10, 15, 30, 60, 120, 240, 0}

// Native submenus can be reached with either mouse or keyboard, including
// when no SSH session exists. Idle time is per tab, the file limit is global.
func submenuOptions(parent int) []entry {
	if parent == cmdPanelColors {
		return []entry{{cmdPanelsLight, "浅色（默认）"}, {cmdPanelsDark, "深色"}}
	}
	if parent == cmdParallel {
		options := make([]entry, remote.MaxParallelTransfers)
		for i := range options {
			label := fmt.Sprintf("%d 个文件", i+1)
			if i+1 == remote.DefaultParallelTransfers {
				label += "（默认）"
			}
			options[i] = entry{cmdParallelBase + i, label}
		}
		return options
	}
	if parent != cmdIdle {
		return nil
	}
	items := make([]entry, len(idleMinutes))
	for i, n := range idleMinutes {
		label := fmt.Sprintf("%d 分钟", n)
		if n == defaultIdleMinutes {
			label += "（默认）"
		}
		if n == 0 {
			label = "永不超时"
		}
		items[i] = entry{cmdIdleBase + i, label}
	}
	return append(items, entry{cmdIdleCustom, "自定义分钟数…"})
}
func parallelValue(id int) int {
	if n := id - cmdParallelBase + 1; n >= 1 && n <= remote.MaxParallelTransfers {
		return n
	}
	return 0
}
func (a *desktop) limitValue(id int) (value int, ok bool) {
	if i := id - cmdIdleBase; i >= 0 && i < len(idleMinutes) {
		return idleMinutes[i], true
	}
	return 0, false
}
func (a *desktop) applyIdle(n int) {
	if n < 0 || n > maxIdleMinutes {
		return
	}
	a.prefs.IdleMinutes = n
	a.refreshIdleLabels()
	a.remote.SetIdleTimeout(time.Duration(n) * time.Minute)
	a.prefsChanged()
	msg := "已关闭空闲断开"
	if n > 0 {
		msg = fmt.Sprintf("各会话在 %d 分钟无输入后断开，文件传输期间暂停计时", n)
	}
	a.toast(msg, false)
}
func (a *desktop) appendOptions(parent win.HMENU, item entry, options []entry) bool {
	child := win.CreatePopupMenu()
	if child == 0 {
		return false
	}
	for i, v := range options {
		var flags uintptr
		if item.id == cmdParallel && i == 10 {
			flags = 0x20 // MF_MENUBARBREAK: two columns of ten on small displays.
		}
		if !appendNative(child, flags, uintptr(v.id), v.title) {
			win.DestroyMenu(child)
			return false
		}
	}
	if !appendNative(parent, menuPopup, uintptr(child), item.title) {
		win.DestroyMenu(child)
		return false
	}
	a.refreshOptions(child, options)
	return true
}
func (a *desktop) refreshOptions(menu win.HMENU, items []entry) {
	for _, v := range items {
		flags := uintptr(0)
		if a.checked(v.id) {
			flags = menuChecked
		}
		checkItem.Call(uintptr(menu), uintptr(v.id), flags)
		if a.canRun(v.id) {
			win.EnableMenuItem(menu, uint32(v.id), 0)
		} else {
			win.EnableMenuItem(menu, uint32(v.id), menuGray)
		}
	}
}

func (a *desktop) idleDialog() {
	p := a.prefs
	var parent *popup
	if a.modal != nil && a.modal.kind == "settings" {
		parent = a.modal
		p = parent.prefs
	}
	d := &popup{kind: "idle-timeout", icon: "Clock3", title: "全局会话超时", parent: parent, prefs: p, neverIdle: p.IdleMinutes == 0}
	a.display(d, "minutes")
}
func (a *desktop) drawIdle(r rect, d *popup) {
	n := d.prefs.IdleMinutes
	if n == 0 {
		n = defaultIdleMinutes
	}
	if !d.neverIdle {
		a.lineField(rect{r.x, r.y, 216, 58}, "minutes", "无输入后断开（分钟）", strconv.Itoa(n), "1 到 10080", false)
	} else {
		a.c.text(rect{r.x, r.y, 220, 20}, "无输入后断开（分钟）", 12, normal, label, left)
		a.c.box(rect{r.x, r.y + 21, 216, 33}, panel, border, 5)
		a.c.text(rect{r.x + 10, r.y + 21, 196, 33}, "已关闭", 13, normal, dim, left)
	}
	a.check("never-idle", rect{r.x + 242, r.y + 23, 190, 30}, "永不自动断开", &d.neverIdle)
	a.c.box(rect{r.x, r.y + 71, r.w, 90}, pale, pale, 6)
	for i, s := range []string{"适用于所有已连接和新开的标签，分别计时。默认 30 分钟，最长 7 天。", "监控、保活和终端输出不会重置计时。文件传输排队或运行时暂停。", "选择永不自动断开后，服务器或网络设备仍可能主动断开。"} {
		a.c.text(rect{r.x + 10, r.y + 78 + 25*i, r.w - 20, 24}, s, 12, normal, label, left)
	}
}
func (a *desktop) saveIdle(d *popup) {
	n := 0
	if !d.neverIdle {
		value := strings.TrimSpace(a.value("minutes"))
		v, err := strconv.ParseUint(value, 10, 16)
		if err != nil || v == 0 || v > maxIdleMinutes {
			a.toast("请填写 1 到 10080 的整数，或勾选永不自动断开", true)
			a.focus("minutes")
			return
		}
		n = int(v)
	}
	if d.parent != nil {
		d.parent.prefs.IdleMinutes = n
		a.display(d.parent, "terminal")
		return
	}
	a.dismiss()
	a.applyIdle(n)
}
