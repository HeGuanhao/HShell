package main

import (
	"strconv"
	"strings"

	"github.com/HeGuanhao/HShell/internal/diag"
)

func (a *desktop) forwardMenu() {
	t := a.active
	if !t.online() {
		return
	}
	items := []menuItem{menuAction("新建本地转发…", func() {
		if t != a.active || !t.online() {
			return
		}
		a.display(&popup{kind: "forward", title: "本地端口转发", icon: "Network", tab: t}, "name")
	})}
	rules := a.remote.Forwards(t.id)
	if len(rules) > 0 {
		items = append(items, menuItem{})
	}
	for _, rule := range rules {
		text := rule.Local + " → " + rule.Target
		items = append(items, menuAction("停止 "+menuName(text), func() {
			if a.confirm("停止本地转发", "确定停止 "+text+" 并关闭相关连接？") {
				a.remote.StopForward(t.id, rule.Local)
			}
		}))
	}
	a.menu(items...)
}

func (a *desktop) addForward(t *sessionTab) error {
	if a.active != t || !t.online() {
		return diag.New(diag.Disconnected, "当前连接已失效")
	}
	local, e1 := strconv.Atoi(strings.TrimSpace(a.value("name")))
	port, e2 := strconv.Atoi(strings.TrimSpace(a.value("port")))
	if e1 != nil || e2 != nil {
		return diag.New(diag.Port, "请填写数字端口")
	}
	rule, err := a.remote.ForwardLocal(t.id, local, a.value("host"), port)
	if err != nil {
		return err
	}
	a.dismiss()
	a.toast("已转发 "+rule.Local+" → "+rule.Target, false)
	return nil
}

func (a *desktop) drawAction(d *popup, b rect) {
	row := func(offset int) rect { return rect{b.x, b.y + offset, b.w, 54} }
	note := func(offset int, s string) { a.c.text(rect{b.x, b.y + offset, b.w, 21}, s, 12, normal, label, left) }
	switch d.kind {
	case "favorite":
		a.lineField(row(0), "name", "名称", d.old, "例如 查看服务日志", false)
		a.lineField(row(64), "filename", "命令模板", d.dir, "journalctl -u {{input}} -n 100", false)
		note(129, "支持 {{host}}、{{user}}、{{port}}、{{dir}} 和 {{input}}。")
		note(154, "仅填入命令栏，核对后按 Enter 执行。请勿收藏密码或令牌。")
	case "argument":
		note(0, d.dir)
		a.lineField(row(32), "filename", "替换 {{input}} 的文本", "", "按原样替换，不进行 Shell 转义", false)
		note(98, "只会填入命令栏，执行前请核对引号和特殊字符。")
	case "workspace":
		a.lineField(row(0), "name", "工作区名称", "", "例如 生产巡检", false)
		note(70, "保存当前标签顺序与分屏布局，不保存命令、输出或监控数据。")
	case "forward":
		note(0, "通过 "+login(d.tab.p)+" 转发，随当前会话断开而关闭。")
		a.lineField(row(32), "name", "本机端口 · 仅限 127.0.0.1", "0", "0 表示自动分配", false)
		a.lineField(rect{b.x, b.y + 101, b.w - 125, 54}, "host", "从服务器访问的目标地址", "127.0.0.1", "IP 或主机名", false)
		a.lineField(rect{b.right() - 110, b.y + 101, 110, 54}, "port", "目标端口", "", "1–65535", false)
		note(165, "本机其他进程也能访问该端口，请按需开启。")
	}
}
