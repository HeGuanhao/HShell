package main

import (
	"fmt"
	"slices"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
)

type tabAction uint8

const (
	disconnectTab tabAction = iota
	reconnectTab
	reconnectAll
)

type tabCommand struct {
	action          tabAction
	id, title, icon string
	width           int
}

var tabCommands = [...]tabCommand{
	{disconnectTab, "session-disconnect", "断开连接", "Unplug", 101},
	{reconnectTab, "session-reconnect", "重连", "RefreshCw", 75},
	{reconnectAll, "session-reconnect-all", "重连所有", "Layers3", 104},
}

func (cmd tabCommand) enabled(t *sessionTab) bool {
	return t != nil && (cmd.action != disconnectTab || t.state != "closed")
}

func (cmd tabCommand) label(t *sessionTab) string {
	if cmd.action == disconnectTab && t.state == "opening" {
		return "取消连接"
	}
	return cmd.title
}

func (a *desktop) savedProfile(t *sessionTab) (profiles.Profile, bool) {
	for _, p := range a.profiles {
		if p.ID == t.p.ID {
			return p, true
		}
	}
	return profiles.Profile{}, false
}

func (a *desktop) requestTabAction(t *sessionTab, action tabAction) {
	a.dismissTabMenu()
	if a.modal != nil || a.closing || t == nil || a.tabByID(t.id) != t || !tabCommands[action].enabled(t) {
		return
	}
	if action == reconnectTab {
		if _, ok := a.savedProfile(t); !ok {
			a.problem(diag.Missing, "连接记录已删除，当前会话保持不变")
			return
		}
		if t.state == "closed" {
			a.reconnect(t, false)
			return
		}
	}
	cmd := tabCommands[action]
	a.display(&popup{kind: "session", title: cmd.label(t), icon: cmd.icon, tab: t, action: action}, "terminal")
}

func (a *desktop) drawTabConfirmation(r rect) {
	d := a.modal
	t := d.tab
	title := t.p.Name + "   ·   " + login(t.p)
	detail := "将断开 SSH 并停止此会话的传输。"
	note := "标签和屏幕内容会保留，之后可以原地重连。"
	switch d.action {
	case reconnectTab:
		if p, ok := a.savedProfile(t); ok {
			title = p.Name + "   ·   " + login(p)
		}
		detail = "将断开此会话，按已保存的连接信息重新登录。"
		note = "未完成的传输会停止，终端命令不会自动重发。"
	case reconnectAll:
		n := 0
		for _, tab := range a.tabs {
			if _, ok := a.savedProfile(tab); ok {
				n++
			}
		}
		title = fmt.Sprintf("将重新连接 %d 个已打开的会话", n)
		if n < len(a.tabs) {
			title += fmt.Sprintf("，跳过 %d 个已删除记录的标签", len(a.tabs)-n)
		}
		detail = "现有连接会中断，未完成的传输会停止。"
		note = "保留标签顺序和当前页。未保存的密码需要重新输入。"
	}
	c := &a.c
	c.text(rect{r.x, r.y, r.w, 28}, title, 14, bold, textColor, left)
	c.text(rect{r.x, r.y + 34, r.w, 23}, detail, 13, normal, textColor, left)
	c.text(rect{r.x, r.y + 61, r.w, 23}, note, 12, normal, label, left)
}

// This is entered only by the confirmation button, never by a hover or
// the Enter key. A batch visits open tabs, including duplicate profiles,
// without ever opening another saved profile or replaying a command.
func (a *desktop) applyTabAction(d *popup) {
	if d != a.modal || d.kind != "session" {
		return
	}
	a.dismiss()
	t := d.tab
	if d.action == disconnectTab {
		if a.tabByID(t.id) == t && t.state != "closed" {
			a.remote.Stop(t.id)
		}
		return
	}
	targets := []*sessionTab{t}
	if d.action == reconnectAll {
		targets = slices.Clone(a.tabs)
	}
	skipped := 0
	for _, old := range targets {
		p, ok := a.savedProfile(old)
		if !ok || a.tabByID(old.id) != old {
			skipped++
			continue
		}
		if p.Auth == "password" && !p.Remembered {
			// Keep the original session usable until credentials are provided.
			old.prompt = &p
			continue
		}
		a.connect(p, "", old)
	}
	if skipped > 0 {
		a.problem(diag.Missing, fmt.Sprintf("已跳过 %d 个缺少连接记录的标签", skipped))
	}
	a.nextChallenge()
}
