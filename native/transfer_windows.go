package main

import (
	"fmt"
	"strings"

	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/lxn/win"
)

func transferAmount(t remote.Transfer) (int64, int64) {
	if t.CheckTotal > 0 {
		return t.Checked, t.CheckTotal
	}
	return t.Completed, t.Total
}

func transferPercent(done, total int64) string {
	switch {
	case total <= 0:
		return ""
	case done >= total:
		return "100%"
	case done <= 0:
		return "0%"
	}
	pct := int(100 * float64(done) / float64(total))
	if pct == 0 {
		return "<1%"
	}
	return fmt.Sprintf("%d%%", min(pct, 99))
}

func transferStage(t remote.Transfer) string {
	if t.Step != "" {
		return t.Step
	}
	if t.Direction == "archive" {
		return "打包下载"
	}
	if t.Total <= 0 {
		return "准备中"
	}
	if t.Direction == "upload" {
		return "上传中"
	}
	return "下载中"
}

func (a *desktop) showTransfers() {
	a.files.tasks = true
	a.files.tasksScroll = 0
	if p := a.floatFiles; p != nil {
		if win.IsIconic(p.hwnd) {
			win.ShowWindow(p.hwnd, win.SW_RESTORE)
		}
		if win.IsWindowVisible(p.hwnd) {
			win.SetForegroundWindow(p.hwnd)
		}
	} else if a.prefs.Folded {
		a.foldFiles()
	}
	a.invalidate()
}

// Keep the terminal usable while jobs run. The file strip has room for the
// name and a meter; the main status bar stays visible even with a detached pane.
func (a *desktop) drawTransferSummary(r rect, footer bool) int {
	ui, c := a.panelColors(), &a.c
	var current *remote.Transfer
	var up, down int64
	var running, queued, checking int
	for i := range a.transfers {
		t := &a.transfers[i].Transfer
		switch t.State {
		case "queued":
			queued++
		case "running":
			current = t
			running++
			if t.CheckTotal > 0 {
				checking++
			} else if t.Direction == "upload" {
				up += t.BytesPerSecond
			} else {
				down += t.BytesPerSecond
			}
		}
	}
	if running+queued == 0 || r.w < 76 {
		return 0
	}
	icon, tint := "ArrowDownUp", ui.blue
	var text, name, amount string
	var done, total int64
	switch running {
	case 0:
		text = fmt.Sprintf("%d 项排队中", queued)
	case 1:
		t := *current
		icon, name = "ArrowDown", t.Name
		if t.Direction == "upload" {
			icon, tint = "ArrowUp", ui.green
		}
		done, total = transferAmount(t)
		text = transferStage(t)
		if t.Folder && strings.HasPrefix(text, "传输文件夹") {
			text = "文件夹"
		}
		if total > 0 {
			text += "  " + transferPercent(done, total)
			amount = pretty(done) + " / " + pretty(total)
		} else if done > 0 {
			text += "  " + pretty(done)
		}
		if t.BytesPerSecond > 0 {
			text += "  ·  " + pretty(t.BytesPerSecond) + "/s"
		}
	default:
		text = fmt.Sprintf("%d 项进行中", running)
		if up > 0 {
			text += "   ↑ " + pretty(up) + "/s"
		}
		if down > 0 {
			text += "   ↓ " + pretty(down) + "/s"
		}
		if checking > 0 {
			text += fmt.Sprintf("   核验 %d 项", checking)
		}
	}
	id := "transfer-strip"
	width := c.measure(text, 12, bold) + 32
	if footer {
		id = "transfer-status"
		r.x, r.w = r.right()-min(r.w, width), min(r.w, width)
	} else {
		if width > r.w {
			return 0 // the footer still shows the full reading
		}
		if amount != "" && width+230 <= r.w {
			amount = "   " + amount
		} else {
			amount = ""
		}
		r.w = min(r.w, width+c.measure(amount, 12, normal)+min(208, c.measure(name, 12, normal)+16))
	}
	a.area(id, r, "查看传输列表  "+name, a.showTransfers)
	if a.hot == id {
		c.box(r, ui.pale, ui.pale, 4)
	}
	c.symbol(rect{r.x + 5, r.y + (r.h-15)/2, 15, 15}, icon, tint)
	y := r.y
	if !footer && total > 0 {
		y -= 3
		bar := rect{r.x + 25, r.bottom() - 5, r.w - 31, 3}
		c.fill(bar, ui.border)
		if done > 0 {
			bar.w = clamp(int(float64(done)*float64(bar.w)/float64(total)), 1, bar.w)
			c.fill(bar, tint)
		}
	}
	c.text(rect{r.x + 25, y, min(width, r.w) - 26, r.h}, text, 12, bold, tint, left)
	if !footer && name != "" {
		w := c.measure(amount, 12, normal)
		c.text(rect{r.x + width + 4, y, r.w - width - w - 8, r.h}, name, 12, normal, ui.label, left)
		c.text(rect{r.right() - w - 4, y, w, r.h}, amount, 12, normal, ui.dim, right)
	}
	return r.w
}
