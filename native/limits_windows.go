package main

import (
	"fmt"
	"slices"
	"time"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

const (
	defaultIdleMinutes = 30
	cmdIdleBase        = 2700
	cmdParallelBase    = 2750
)

var idleMinutes = []int{1, 5, 10, 15, 30, 60, 120, 240, 0}

// Native submenus can be reached with either mouse or keyboard, including
// when no SSH session exists. Idle time is per tab, the file limit is global.
func limitOptions(parent int) []entry {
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
	return items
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
	if !slices.Contains(idleMinutes, n) {
		return
	}
	a.prefs.IdleMinutes = n
	a.remote.SetIdleTimeout(time.Duration(n) * time.Minute)
	a.prefsChanged()
	msg := "已关闭空闲断开"
	if n > 0 {
		msg = fmt.Sprintf("各会话在 %d 分钟无输入后断开，文件传输期间暂停计时", n)
	}
	a.toast(msg, false)
}
func (a *desktop) appendLimits(parent win.HMENU, item entry, options []entry) bool {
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
	a.refreshLimits(child, options)
	return true
}
func (a *desktop) refreshLimits(menu win.HMENU, items []entry) {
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
