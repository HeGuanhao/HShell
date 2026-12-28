package main

import "strconv"

// Embedded to preserve the original top-level Font and Theme keys in settings.
// Zero-valued additions preserve the appearance of pre-existing installations.
type appearance struct {
	Font, Theme                      int
	Face, Weight, CJKWeight, Spacing int
	CommandColors, StatusColors      bool
	DarkPanels                       bool
}

func defaultAppearance() appearance { return appearance{Font: 15} }
func (p *appearance) normalize() {
	p.Font = clamp(p.Font, 11, 25)
	if p.Theme < 0 || p.Theme >= len(schemes) {
		p.Theme = 0
	}
	if p.Face < 0 || p.Face >= len(fontChoices) {
		p.Face = 0
	}
	if p.Weight < 0 || p.Weight > 2 || p.Face == 0 && p.Weight == 1 {
		p.Weight = 0
	}
	if p.CJKWeight < 0 || p.CJKWeight > 2 {
		p.CJKWeight = 0
	}
	if p.Spacing < 0 || p.Spacing > 2 {
		p.Spacing = 0
	}
}
func (p appearance) fontSpec(dpi int) fontSpec {
	return fontSpec{p.Face, p.Weight, p.CJKWeight, p.Font, dpi}
}
func (p appearance) cellSize() (int, int) {
	return (p.Font*3 + 2) / 5, p.Font + [...]int{6, 4, 10}[p.Spacing]
}
func (p *appearance) comfortable() {
	// Preserve the user's colors and any existing syntax preferences.
	p.Face, p.Weight, p.CJKWeight, p.Font, p.Spacing = 1, 1, 2, 17, 2
}

func (a *desktop) appearanceDialog(comfort bool) {
	d := &popup{kind: "appearance", title: "终端与面板外观", icon: "Monitor", prefs: a.prefs}
	if parent := a.modal; parent != nil && parent.kind == "settings" {
		d.parent = parent
		d.prefs = parent.prefs
	}
	if comfort {
		d.prefs.comfortable()
	}
	a.display(d, "terminal")
}

func (a *desktop) applyAppearance(p appearance) {
	old := a.prefs.appearance
	if p == old {
		return
	}
	a.prefs.appearance = p
	if !p.CommandColors && !p.StatusColors {
		for _, t := range a.tabs {
			t.colors = colorGrid{}
		}
	}
	w, h := p.cellSize()
	ow, oh := old.cellSize()
	if w != ow || h != oh {
		a.resizeTerminal()
	}
	a.prefsChanged()
}

func (a *desktop) drawAppearance(r rect) {
	c, d := &a.c, a.modal
	p := &d.prefs.appearance
	x, y := r.x, r.y
	var names [len(fontChoices)]string
	for i, choice := range fontChoices {
		names[i] = choice.name
	}
	names[0] += "（默认）"
	chinese := []string{"跟随英文", "常规", "加粗"}
	weight := []string{"常规", "中等", "加粗"}
	space := []string{"标准", "紧凑", "宽松"}
	var sizes [15]string
	for i := range sizes {
		sizes[i] = strconv.Itoa(11+i) + " px"
	}
	col := (r.w - 48) / 6
	familyWidth := r.w - 4*col - 48
	a.selectBox(rect{x, y, familyWidth, 56}, "appearance-face", "等宽字体", names[p.Face], names[:], func(i int) { p.Face = i; p.normalize() })
	x += familyWidth + 12
	weights := weight
	if p.Face == 0 {
		weights = []string{weight[0], weight[2]}
	}
	a.selectBox(rect{x, y, col, 56}, "appearance-weight", "英文字重", weight[p.Weight], weights, func(i int) {
		if p.Face == 0 {
			i *= 2
		}
		p.Weight = i
	})
	x += col + 12
	a.selectBox(rect{x, y, col, 56}, "appearance-cjk", "中文字重", chinese[p.CJKWeight], chinese, func(i int) { p.CJKWeight = i })
	x += col + 12
	a.selectBox(rect{x, y, col, 56}, "appearance-size", "字号", sizes[p.Font-11], sizes[:], func(i int) { p.Font = i + 11 })
	x += col + 12
	a.selectBox(rect{x, y, col, 56}, "appearance-spacing", "行距", space[p.Spacing], space, func(i int) { p.Spacing = i })
	x, y = r.x, y+62
	cell := (r.w + 12) / 4
	c.text(rect{x, y, 100, 20}, "终端配色", 12, normal, label, left)
	c.text(rect{x + cell*3, y, cell - 12, 20}, "监控与文件面板", 12, normal, label, left)
	y += 23
	for i, theme := range schemes {
		id := "scheme-" + strconv.Itoa(i)
		box := rect{x + cell*(i%3), y + (i/3)*41, cell - 12, 32}
		if i == p.Theme || a.hot == id {
			outline := ink(0x99c3fa)
			if i == p.Theme {
				outline = blue
			}
			c.box(box.grow(3), outline, outline, 8)
			c.box(box.grow(1), white, white, 6)
		}
		edge := theme.bg
		if theme.light {
			edge = theme.edge
		}
		c.box(box, theme.bg, edge, 6)
		c.text(rect{box.x + 12, box.y, 70, box.h}, theme.name, 13, bold, theme.fg, left)
		colors := theme.tints
		for j, role := range [...]paintRole{executable, good, warning, failure} {
			c.dot(box.right()-79+j*12, box.y+16, 4, colors[role])
		}
		if i == p.Theme {
			c.dot(box.right()-17, box.y+16, 9, blue)
			c.symbol(rect{box.right() - 24, box.y + 9, 14, 14}, "Check", white)
		}
		a.area(id, box, theme.name, func() { p.Theme = i; a.invalidate() })
	}
	for i, ui := range [...]*panelPalette{&lightPanels, &darkPanels} {
		dark := i == 1
		id, name := "panels-light", "浅色"
		if dark {
			id, name = "panels-dark", "深色"
		}
		box := rect{x + cell*3, y + i*61, cell - 12, 53}
		if p.DarkPanels == dark || a.hot == id {
			edge := ink(0x99c3fa)
			if p.DarkPanels == dark {
				edge = blue
			}
			c.box(box.grow(3), edge, edge, 8)
			c.box(box.grow(1), white, white, 6)
		}
		c.box(box, ui.rail, ui.border, 6)
		c.symbol(rect{box.x + 12, box.y + 10, 15, 15}, "Activity", ui.blue)
		c.symbol(rect{box.x + 12, box.y + 29, 15, 15}, "Folder", ui.amber)
		c.text(rect{box.x + 38, box.y, 58, 53}, name, 13, bold, ui.text, left)
		if p.DarkPanels == dark {
			c.dot(box.right()-17, box.y+26, 9, blue)
			c.symbol(rect{box.right() - 24, box.y + 19, 14, 14}, "Check", white)
		}
		a.area(id, box, name+"监控与文件面板", func() { p.DarkPanels = dark; a.invalidate() })
	}
	y += 121
	a.check("appearance-commands", rect{x, y, 154, 26}, "命令与参数着色", &p.CommandColors)
	a.check("appearance-status", rect{x + 157, y, 153, 26}, "日志状态着色", &p.StatusColors)
	note := "仅在本地显示，保留远端 ANSI 颜色"
	fg := label
	if c.sample.fallback {
		note = "此设备无法加载所选字体，已回退到 Consolas"
		fg = red
	}
	c.text(rect{x + 310, y, r.w - 310, 26}, note, 12, normal, fg, right)
	y += 30
	preview := rect{x, y, r.w, r.bottom() - y - 8}
	a.appearancePreview(preview, p)
}

func (a *desktop) appearancePreview(box rect, p *appearance) {
	c, d := &a.c, a.modal
	if d.demo == nil || previewWide(p.Font) != previewWide(d.demoSize) {
		d.demoSize = p.Font
		// The preview never attaches to an SSH transport or a user profile.
		d.demo = newSession(blank(), 66, 4, 0)
		refreshPreview(d.demo, p.Font)
	}
	theme := schemes[p.Theme]
	c.box(box, theme.bg, theme.edge, 7)
	_, h := p.cellSize()
	content := box
	// The regular terminal reserves 44 px for its command bar. Clip to the
	// preview instead, using the exact same GDI runs, grid and coloring.
	clip := c.clip(box.pad(2, 2))
	rows := clamp((box.h-6)/h, 1, 4)
	content.y = box.y + max(3, (box.h-rows*h)/2) - 10
	content.h = rows*h + 56
	a.drawGrid(d.demo, theme, content, *p, &c.sample, 0)
	c.restore(clip)
}

func previewWide(font int) bool { return font <= 19 }

func refreshPreview(t *sessionTab, font int) {
	text := "dev@web:~$ tail -n 10 app.log | grep \"api\"\r\n" +
		"INFO   api-01  Running    服务已启动\r\n" +
		"WARN   重试 2/3    ERROR  timeout\r\n" +
		"Aa Bb  0O  1lI  8B  {} []  中文等宽预览"
	if previewWide(font) {
		text = "dev@web:~$ tail -n 10 /var/log/app.log | grep \"api\" && echo $HOME\r\n" +
			"10:28:01  INFO   api-01   Running   服务已启动   192.0.2.18\r\n" +
			"10:28:02  WARN   重试 2/3   ERROR   connection timeout\r\n" +
			"Aa Bb   0O  1lI  8B   [] {}   /home/运维/配置文件.yaml"
	}
	_, _ = t.term.Write([]byte(text))
	t.close()
}

func (a *desktop) appearanceFooter(x, y, leftX int) {
	d := a.modal
	a.button("comfortable", rect{leftX, y, 108, 33}, "舒适阅读", "", false, func() { d.prefs.comfortable(); a.invalidate() })
	a.link("appearance-reset", rect{leftX + 120, y, 113, 33}, "恢复默认外观", "", blue, func() { d.prefs.appearance = defaultAppearance(); a.invalidate() })
	tip := "示例仅供预览，应用后对所有标签生效"
	action := "应用"
	if d.parent != nil {
		tip = "返回偏好设置后，点击「应用」生效"
		action = "确定"
	}
	a.c.text(rect{leftX + 237, y, x - leftX - 425, 33}, tip, 12, normal, label, left)
	a.button("cancel", rect{x - 170, y, 78, 33}, "取消", "", false, a.dismissOrBack)
	a.button("apply", rect{x - 81, y, 81, 33}, action, "", true, func() { a.submitDialog(true) })
}
