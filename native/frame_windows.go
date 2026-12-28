package main

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
)

func (a *desktop) area(id string, r rect, tip string, click func()) *zone {
	a.areas = append(a.areas, zone{rect: r, id: id, tip: tip, click: click})
	return &a.areas[len(a.areas)-1]
}
func (a *desktop) hit(x, y int) *zone {
	if z := a.tabMenu.hit(x, y); z != nil {
		return z
	}
	for i := len(a.areas) - 1; i >= 0; i-- {
		if a.areas[i].in(x, y) {
			return &a.areas[i]
		}
	}
	return nil
}
func (a *desktop) tool(id string, r rect, icon, tip string, color ink, click func()) {
	a.styledTool(&lightPanels, id, r, icon, tip, color, click)
}
func (a *desktop) styledTool(ui *panelPalette, id string, r rect, icon, tip string, color ink, click func()) {
	c := &a.c
	if click == nil {
		color = ui.hint
	} else {
		a.area(id, r, tip, click)
		if a.hot == id {
			if color == soft || color == sky {
				c.box(r, 0x304762, 0x304762, 5)
				color = white
			} else {
				c.box(r, ui.toolHover, ui.toolHover, 5)
				if color != ui.red {
					color = ui.blue
				}
			}
		}
	}
	n := min(17, r.h-9)
	c.symbol(rect{r.x + (r.w-n)/2, r.y + (r.h-n)/2, n, n}, icon, color)
}
func (a *desktop) link(id string, r rect, title, icon string, tint ink, fn func()) {
	a.styledLink(&lightPanels, id, r, title, icon, tint, fn)
}
func (a *desktop) styledLink(ui *panelPalette, id string, r rect, title, icon string, tint ink, fn func()) {
	c := &a.c
	if fn != nil {
		a.area(id, r, title, fn)
		if a.hot == id {
			if tint == soft || tint == white || tint == sky {
				tint = white
				c.box(r, 0x274665, 0x274665, 5)
			} else {
				c.box(r, ui.pale, ui.pale, 5)
				if tint != ui.red {
					tint = ui.blue
				}
			}
		}
	} else {
		tint = ui.hint
	}
	start := r.x + 6
	if icon != "" {
		c.symbol(rect{start, r.y + (r.h-16)/2, 16, 16}, icon, tint)
		start += 22
	}
	c.text(rect{start, r.y, r.right() - start - 4, r.h}, title, 13, normal, tint, left)
}
func (a *desktop) button(id string, r rect, title, icon string, primary bool, fn func()) {
	c := &a.c
	bg, fg, line := white, textColor, border
	if primary {
		bg, fg, line = blue, white, blue
		if id == "confirm-delete" {
			bg, line = red, red
		}
	}
	if fn == nil {
		fg = hint
		bg = panel
		line = border
	} else {
		a.area(id, r, title, fn)
		if a.hot == id {
			if primary {
				bg = 0x1462c7
				if id == "confirm-delete" {
					bg = 0xb4232a
				}
				line = bg
			} else {
				bg = pale
				fg = blue
				line = 0xb6cff4
			}
		}
	}
	c.box(r, bg, line, 6)
	if icon != "" {
		x := max(r.x+5, r.x+(r.w-c.measure(title, 13, normal)-22)/2)
		c.symbol(rect{x, r.y + (r.h-16)/2, 16, 16}, icon, fg)
		c.text(rect{x + 22, r.y, r.right() - x - 24, r.h}, title, 13, normal, fg, left)
	} else {
		c.text(r.pad(4, 0), title, 13, normal, fg, center)
	}
}
func (a *desktop) drawFrame() {
	ui := a.panelColors()
	c, w, h := &a.c, a.w, a.h
	c.fill(rect{0, 0, w + 1, h + 1}, ui.panel)
	sidebar := clamp(a.prefs.Left, 204, w*36/100)
	if a.prefs.NoSidebar || a.floatMonitor != nil {
		sidebar = 0
	}
	size := clamp(a.prefs.Bottom, 165, (h-68)*51/100)
	if a.prefs.Folded {
		size = 36
	}
	if a.floatFiles != nil {
		size = 0
	}
	a.loc.left = rect{0, 43, sidebar, h - 68}
	a.loc.files = rect{sidebar, h - 25 - size, w - sidebar, size}
	a.loc.term = rect{sidebar, 43, w - sidebar, h - 68 - size}
	a.drawToolbar()
	if sidebar > 0 {
		a.drawMonitor(a.loc.left)
	}
	if a.active == nil {
		a.views = nil
		a.drawWelcome(a.loc.term)
	} else {
		a.drawPanes(a.loc.term)
	}
	if a.floatFiles == nil {
		a.drawFiles(a.loc.files)
	}
	if sidebar > 0 {
		c.fill(rect{sidebar - 1, 43, 1, h - 68}, ui.border)
		a.area("splitLeft", rect{sidebar - 3, 43, 6, h - 68}, "拖动调整监控栏宽度，双击复位", nil).twice = func() { a.prefs.Left = 246; a.prefsChanged() }
	}
	if !a.prefs.Folded && a.floatFiles == nil {
		y := a.loc.files.y
		c.fill(rect{sidebar, y, w - sidebar, 4}, ui.faint)
		c.box(rect{(sidebar+w)/2 - 13, y + 1, 26, 2}, ui.hint, ui.hint, 1)
		a.area("splitBottom", rect{sidebar, y - 2, w - sidebar, 7}, "拖动调整文件区高度，双击复位", nil).twice = func() { a.prefs.Bottom = 245; a.prefsChanged() }
	}
	footer := rect{0, h - 25, w, 25}
	c.fill(footer, ui.panel)
	c.fill(rect{0, h - 25, w, 1}, ui.border)
	count := 0
	for _, t := range a.tabs {
		if t.online() {
			count++
		}
	}
	c.logo(&c.smallLogo, 12, h-20, 16)
	a.area("about-logo", rect{8, h - 24, 24, 24}, "关于 HShell · 版本日志", a.about)
	c.text(rect{34, h - 25, 88, 25}, fmt.Sprintf("%d 个活动会话", count), 12, normal, ui.blue, left)
	c.fill(rect{115, h - 18, 1, 12}, ui.border)
	speaker, tip, tint := "Volume2", "单击静音 · 右键设置声音", ui.label
	if a.prefs.Sound.Muted {
		speaker, tip, tint = "VolumeX", "已静音 · 单击恢复 · 右键设置声音", ui.blue
	}
	soundLink := rect{w - 281, h - 24, 28, 23}
	if a.hot == "mute" {
		c.box(soundLink, ui.pale, ui.pale, 4)
		if !a.prefs.Sound.Muted {
			tip = "音量 " + strconv.Itoa(a.prefs.Sound.Volume) + "% · " + tip
		}
		tint = ui.blue
	}
	c.symbol(rect{soundLink.x + 6, h - 20, 16, 16}, speaker, tint)
	a.area("mute", soundLink, tip, a.toggleMute).menu = a.soundDialog
	message, encoding := "就绪", "UTF-8"
	if a.active != nil {
		message = login(a.active.p)
		encoding = strings.ToUpper(a.active.p.Encoding)
	}
	if z := a.hit(a.mx, a.my); z != nil && a.modal == nil && z.tip != "" {
		message = z.tip
	}
	shade := ui.label
	if a.copied {
		message = "已复制到剪贴板"
		shade = ui.green
	}
	if r := a.recording; r != nil && !r.closed {
		message = "● 正在记录 " + r.tab.p.Name + "   " + message
		shade = ui.red
	}
	c.text(rect{128, h - 25, w - 514, 25}, message, 12, normal, shade, left)
	if count := a.pendingCount(); count > 0 {
		c.text(rect{w - 381, h - 25, 90, 25}, fmt.Sprintf("%d 项传输中", count), 12, normal, ui.blue, right)
	}
	icon := "Monitor"
	if a.active.online() {
		icon = "ShieldCheck"
	}
	c.symbol(rect{w - 238, h - 19, 14, 14}, icon, ui.label)
	c.text(rect{w - 220, h - 25, 92, 25}, "SSH   |   "+encoding+"   |", 11, normal, ui.label, right)
	sizeLink := rect{w - 126, h - 24, 54, 23}
	a.area("appearance", sizeLink, "终端外观 · 字体、背景与着色", func() { a.appearanceDialog(false) })
	if a.hot == "appearance" {
		c.box(sizeLink, ui.pale, ui.pale, 4)
	}
	c.text(sizeLink, strconv.Itoa(a.prefs.Font)+" px", 11, bold, ui.blue, center)
	c.text(rect{w - 71, h - 25, 60, 25}, "|   v"+version, 11, normal, ui.label, left)
	a.area("about", rect{w - 68, h - 24, 62, 23}, "关于 HShell · 检查更新", a.about)
}
func (a *desktop) drawToolbar() {
	ui := a.panelColors()
	c, w := &a.c, a.w
	c.fill(rect{0, 42, w, 1}, ui.border)
	start := a.loc.left.w
	if start == 0 {
		start = 130
	}
	a.panelLink("manage", rect{11, 6, 107, 31}, "连接管理", "FolderOpen", ui.text, a.manager)
	if start > 150 {
		a.panelTool("new", rect{start - 38, 7, 28, 28}, "SquarePlus", "新建连接 · Ctrl+N", ui.blue, a.newConnection)
	}
	c.fill(rect{start - 1, 0, 1, 42}, ui.border)
	x := start + 7
	home := rect{x, 6, 99, 37}
	bg, tint := ui.panel, ui.label
	if a.active == nil {
		bg = ui.base
		tint = ui.blue
	} else if a.hot == "home" {
		bg = ui.faint
	}
	c.box(home, bg, bg, 6)
	if a.active == nil {
		c.fill(rect{x, 10, 99, 33}, ui.base)
		c.fill(rect{x + 2, 6, 95, 3}, ui.blue)
	}
	c.symbol(rect{x + 17, 17, 16, 16}, "House", tint)
	c.text(rect{x + 41, 6, 56, 37}, "起始页", 13, normal, tint, left)
	a.area("home", home, "起始页", func() { a.activate(nil) })
	x += 103
	limit := w - 210
	ideal := clamp((limit-x)/max(len(a.tabs), 1), 128, 175)
	capacity := max(1, (limit-x)/ideal)
	if len(a.tabs) > capacity {
		limit -= 32
	}
	if n := slices.Index(a.tabs, a.active); n >= 0 {
		if n < a.firstTab {
			a.firstTab = n
		} else if n >= a.firstTab+capacity {
			a.firstTab = n - capacity + 1
		}
	}
	a.firstTab = clamp(a.firstTab, 0, len(a.tabs)-capacity)
	for i := a.firstTab; i < len(a.tabs) && i < a.firstTab+capacity; i++ {
		t := a.tabs[i]
		id := "tab" + t.id
		width := min(ideal-3, limit-x)
		if width < 65 {
			break
		}
		r := rect{x, 6, width, 37}
		selected := t == a.active
		tint := ui.label
		if selected || a.hot == id || t == a.tabMenu.target {
			bg := ui.faint
			if selected {
				bg = ui.base
				tint = ui.blue
			}
			c.box(r, bg, bg, 6)
			c.fill(rect{x, 12, width, 31}, bg)
			if selected {
				c.fill(rect{x + 3, 6, width - 6, 3}, ui.blue)
			}
		}
		bulb := ui.green
		if !t.online() {
			bulb = ui.amber
		}
		if t.state == "closed" {
			bulb = ui.hint
		}
		c.dot(x+14, 25, 4, bulb)
		c.text(rect{x + 25, 6, width - 51, 37}, t.p.Name, 13, normal, tint, left)
		z := a.area(id, r, login(t.p), func() { a.activate(t) })
		z.tab = t
		z.menu = func() { a.tabContext(t) }
		a.panelTool("close"+t.id, rect{x + width - 26, 13, 23, 23}, "X", "关闭 "+t.p.Name, ui.label, func() { a.closeTab(t, true) })
		x += width + 3
	}
	if len(a.tabs) > capacity {
		a.panelTool("tabs", rect{x, 8, 28, 28}, "Ellipsis", "所有会话", ui.label, func() {
			var entries []menuItem
			for _, tab := range a.tabs {
				entries = append(entries, menuAction(strings.ReplaceAll(tab.p.Name, "&", "&&"), func() { a.activate(tab) }))
			}
			a.menu(entries...)
		})
		x += 31
	}
	a.panelTool("plus", rect{x + 2, 7, 29, 29}, "Plus", "新建连接 · Ctrl+Shift+N", ui.label, a.newConnection)
	x = w - 181
	a.panelTool("sidebar", rect{x, 7, 29, 29}, "PanelLeft", "显示或隐藏监控栏", ui.label, a.toggleSidebar)
	a.panelTool("toggleFiles", rect{x + 32, 7, 29, 29}, "PanelBottom", "展开或收起文件区", ui.label, a.foldFiles)
	c.fill(rect{x + 69, 13, 1, 17}, ui.border)
	a.panelTool("tray", rect{x + 78, 7, 29, 29}, "ChevronsDown", "最小化到托盘", ui.label, a.hide)
	a.panelTool("keys", rect{x + 111, 7, 29, 29}, "Keyboard", "快捷操作", ui.label, a.shortcuts)
	a.panelTool("settings", rect{x + 144, 7, 29, 29}, "Settings2", "偏好设置", ui.label, a.settings)
}
func (a *desktop) reconnectCopy(t *sessionTab) {
	for _, p := range a.profiles {
		if p.ID == t.p.ID {
			a.connect(p, "", nil)
			return
		}
	}
	a.problem(diag.Missing, "该记录已删除")
}
func (a *desktop) foldFiles() {
	if a.floatFiles != nil {
		a.toggleFloating(false)
		return
	}
	a.prefs.Folded = !a.prefs.Folded
	a.prefsChanged()
}
func (a *desktop) drawWelcome(r rect) {
	c := &a.c
	day := !a.prefs.DarkPanels && schemes[a.prefs.Theme].light
	c.wallpaper(r, day)
	fg, muted, accent := white, soft, sky
	fieldBG, fieldBorder, keyBG, keyBorder := ink(0x102a48), ink(0x43607e), ink(0x102741), ink(0x344e69)
	rule, hover := ink(0x32506e), ink(0x203c59)
	if day {
		fg, muted, accent = textColor, ink(0x395673), ink(0x1866c3)
		fieldBG, fieldBorder, keyBG, keyBorder = white, ink(0xb6cfe6), panel, border
		rule, hover = ink(0xc0d6ea), pale
	}
	level := c.clip(r)
	defer c.restore(level)
	lighting := rect{r.right() - 174, r.y + 15, 158, 34}
	a.drawLighting(lighting, day)
	width := min(460, r.w*63/100)
	x := r.x + clamp(r.w*78/1000, 24, 105)
	compact := r.h < 350
	n := min(len(a.profiles), 3)
	if compact {
		n = clamp((r.h-195)/31, 0, n)
	}
	lineH := 36
	heading := 63
	gap := 19
	if compact {
		lineH = 31
		heading = 50
		gap = 8
	}
	block := heading + 48 + gap + 30
	if n > 0 {
		block += gap + 35 + lineH*n
	}
	y := r.y + max(10, (r.h-block)/2)
	if r.h < 200 {
		y = r.y + 6
	}
	c.logo(&c.homeLogo, x, y, 39)
	c.text(rect{x + 54, y - 4, width - 54, 47}, appName, 31, bold, fg, left)
	if v := a.updates.availableVersion(); v != "" {
		caption := "发现新版 v" + v
		flag := rect{x + 180, y + 6, min(c.measure(caption, 13, bold)+49, width-180), 28}
		if flag.y < lighting.bottom()+6 {
			flag.w = min(flag.w, lighting.x-flag.x-8)
		}
		if flag.w > 103 {
			tint := ink(0x1a64cf)
			if a.hot == "new-version" {
				tint = blue
			}
			c.box(flag, tint, tint, 6)
			c.symbol(rect{flag.x + 10, flag.y + 6, 16, 16}, "ArrowDownToLine", white)
			c.text(rect{flag.x + 33, flag.y, flag.w - 40, flag.h}, caption, 13, bold, white, left)
			a.area("new-version", flag, "查看可用更新", a.about)
		}
	}
	y += heading
	q := rect{x, y, width, 47}
	c.box(q, fieldBG, fieldBorder, 8)
	c.symbol(rect{x + 15, y + 15, 17, 17}, "Server", muted)
	a.field("quick", rect{x + 42, y + 13, width - 164, 22}, "", "主机地址 或 user@host:port", fg, fieldBG, normal, 14, false)
	a.button("quickGo", rect{x + width - 111, y + 6, 105, 35}, "快速连接", "ArrowRight", true, a.quickConnect)
	y += 48 + gap
	a.link("new-link", rect{x - 5, y, 99, 31}, "新建连接", "Plus", fg, a.newConnection)
	a.link("book-link", rect{x + 143, y, 102, 31}, "连接管理", "FolderOpen", fg, a.manager)
	for i, key := range []string{"Ctrl+N", "Ctrl+O"} {
		kr := rect{x + 86 + i*148, y + 6, 47, 19}
		c.box(kr, keyBG, keyBorder, 4)
		c.text(kr, key, 11, normal, muted, center)
	}
	if n == 0 {
		return
	}
	y += 30 + gap
	c.fill(rect{x, y, width, 1}, rule)
	c.symbol(rect{x, y + 13, 14, 14}, "Clock3", muted)
	c.text(rect{x + 21, y + 3, 130, 35}, "最近使用", 12, normal, muted, left)
	a.link("all", rect{x + width - 76, y + 5, 76, 30}, "全部连接", "", muted, a.manager)
	c.symbol(rect{x + width - 13, y + 13, 13, 13}, "ChevronRight", muted)
	y += 36
	for i := range n {
		p := a.profiles[i]
		id := "recent" + p.ID
		row := rect{x, y, width, lineH}
		if a.hot == id {
			c.box(row, hover, hover, 5)
		}
		c.symbol(rect{x + 8, y + (lineH-15)/2, 15, 15}, "Server", accent)
		c.text(rect{x + 32, y, width*44/100 - 30, lineH}, p.Name, 13, normal, fg, left)
		c.text(rect{x + width*44/100, y, width*56/100 - 32, lineH}, login(p), 12, mono, muted, right)
		c.symbol(rect{row.right() - 21, y + (lineH-15)/2, 15, 15}, "ArrowRight", accent)
		a.area(id, row, login(p)+" · 单击连接，右键编辑", func() { a.connect(p, "", nil) }).menu = func() { a.profileMenu(p) }
		y += lineH
	}
}

func (a *desktop) quickConnect() {
	value := strings.TrimPrefix(strings.TrimSpace(a.value("quick")), "ssh://")
	if value == "" {
		a.newConnection()
		return
	}
	p := blank()
	at := strings.LastIndex(value, "@")
	if at >= 0 {
		p.User = value[:at]
		value = value[at+1:]
	}
	if host, port, err := net.SplitHostPort(value); err == nil {
		p.Host = host
		p.Port, _ = strconv.Atoi(port)
	} else {
		p.Host = strings.Trim(value, "[]")
	}
	if strings.ContainsAny(p.Host, " /@\\") || p.Host == "" || p.User == "" || p.Port < 1 || p.Port > 65535 ||
		strings.Contains(p.Host, ":") && net.ParseIP(p.Host) == nil {
		a.problem(diag.Profile, "请输入主机地址或 user@host:port")
		return
	}
	var matches []profiles.Profile
	for _, row := range a.profiles {
		if row.Address() == p.Address() && (at < 0 || p.User == row.User) {
			matches = append(matches, row)
		}
	}
	if len(matches) == 1 {
		a.connect(matches[0], "", nil)
		return
	}
	if len(matches) > 1 {
		a.manager()
		a.modal.lookup = p.Host
		return
	}
	a.editor(p, nil)
}
