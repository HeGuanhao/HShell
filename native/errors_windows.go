package main

import (
	"fmt"
	"strings"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/lxn/win"
)

// Keep only a code, never a server error, path, username or terminal text.
func (a *desktop) errorText(code diag.Code, message string) string {
	if code != "" {
		a.lastCode = code
	}
	return code.Text(message)
}

func (a *desktop) problem(code diag.Code, message string) {
	a.toast(a.errorText(code, message), true)
}

func startupProblem(err error) string {
	code := diag.Of(err, diag.DataRoot)
	item, _ := diag.Lookup(code)
	return code.Text(item.Title) + "\n\n" + err.Error() + "\n\n" + item.Advice
}

func (a *desktop) rememberUpdateError(message string) {
	// updateMessage returns only known, local strings.
	prefix, _, ok := strings.Cut(message, " · ")
	if ok {
		a.lastCode = diag.Code(prefix)
	}
}

func (a *desktop) errorGuide() {
	a.display(&popup{kind: "errors", title: "错误码查询", icon: "Search", old: string(a.lastCode)}, "lookup")
}

func guideResults(query string) (string, int) {
	entries := diag.Search(query)
	if len(entries) == 0 {
		return "未找到匹配项。\r\n\r\n请尝试完整错误码或更短的关键词。Windows 和第三方服务也可能返回自己的错误编号。", 0
	}
	var content strings.Builder
	for i, e := range entries {
		if i > 0 {
			content.WriteString("\r\n\r\n")
		}
		content.WriteString(string(e.Code) + "    " + e.Title + "\r\n" + e.Advice)
	}
	return content.String(), len(entries)
}

func (a *desktop) drawErrorGuide(r, body rect, d *popup) {
	c := &a.c
	a.lineField(rect{body.x, body.y, body.w - 112, 56}, "lookup", "输入错误码或关键词", d.old, "例如 HS3001、1618、主机指纹", false)
	a.button("all-errors", rect{body.right() - 100, body.y + 21, 100, 33}, "查看全部", "", false, func() { a.set("lookup", ""); a.focus("lookup"); a.invalidate() })
	query := a.value("lookup")
	area := rect{body.x, body.y + 93, body.w, body.h - 99}
	c.box(area, white, border, 6)
	// Preserve selection and scroll position unless the query actually changed.
	if a.fields["notices"] == nil || query != d.lookup {
		var content string
		content, d.top = guideResults(query)
		d.lookup = query
		if f := a.fields["notices"]; f != nil {
			a.set("notices", content)
			win.SendMessage(f.hwnd, win.EM_SETSEL, 0, 0)
			win.SendMessage(f.hwnd, win.EM_SCROLLCARET, 0, 0)
		} else {
			a.field("notices", area.pad(13, 10), content, "", textColor, white, normal, 14, false)
		}
	}
	a.field("notices", area.pad(13, 10), "", "", textColor, white, normal, 14, false)
	c.text(rect{body.x, body.y + 61, body.w, 25}, fmt.Sprintf("查询结果    %d 条", d.top), 13, bold, textColor, left)
	if a.lastCode != "" {
		a.link("recent-error", rect{body.right() - 185, body.y + 58, 185, 29}, "最近一次  "+string(a.lastCode), "Clock3", blue, func() {
			a.set("lookup", string(a.lastCode))
			a.focus("lookup")
			a.invalidate()
		})
	}
	foot := rect{r.x + 1, r.bottom() - 57, r.w - 2, 55}
	c.fill(foot, rail)
	c.fill(rect{foot.x, foot.y, foot.w, 1}, border)
	c.text(rect{body.x, foot.y + 10, body.w - 100, 33}, "离线查询    ·    本次运行只记住最近的错误码", 12, normal, label, left)
	a.button("close-errors", rect{body.right() - 80, foot.y + 10, 80, 33}, "关闭", "", true, a.dismiss)
}
