package main

// These colors belong to the monitor and SFTP surfaces only. In particular,
// neither ANSI/truecolor runs nor the Win32 menu and dialogs are recolored.
type panelPalette struct {
	base, rail, panel, card, border, faint, line ink
	pale, selected, hover, toolHover, thumb      ink
	text, label, dim, hint                       ink
	blue, green, amber, red                      ink
}

var lightPanels = panelPalette{
	base: white, rail: rail, panel: panel, card: 0xebf1f8, border: border, faint: faint, line: 0xf0f3f8,
	pale: pale, selected: 0xe0eeff, hover: 0xf3f8ff, toolHover: 0xe3edfb, thumb: 0xb8c8db,
	text: textColor, label: label, dim: dim, hint: hint,
	blue: blue, green: green, amber: amber, red: red,
}

var darkPanels = panelPalette{
	base: 0x171e28, rail: 0x1c2532, panel: 0x202b3a, card: 0x253346, border: 0x344459, faint: 0x293648, line: 0x253140,
	pale: 0x233e5e, selected: 0x294768, hover: 0x212f40, toolHover: 0x2a405b, thumb: 0x556c89,
	text: 0xe3ebf7, label: 0xb9cbe2, dim: 0x9bafc8, hint: 0x6e849e,
	blue: 0x86c4ff, green: 0x57dcba, amber: 0xffbf65, red: 0xff909b,
}

func (a *desktop) panelColors() *panelPalette {
	if a.prefs.DarkPanels {
		return &darkPanels
	}
	return &lightPanels
}

func (a *desktop) panelTool(id string, r rect, icon, tip string, color ink, click func()) {
	a.styledTool(a.panelColors(), id, r, icon, tip, color, click)
}

func (a *desktop) panelLink(id string, r rect, title, icon string, tint ink, fn func()) {
	a.styledLink(a.panelColors(), id, r, title, icon, tint, fn)
}

const (
	nightTheme = 1 // 石墨黑
	dayTheme   = 2 // 浅色
)

// A preset changes colors only. A mixed pair remains a custom choice until
// the user explicitly clicks a preset; opening the welcome page never writes.
func (a *desktop) chooseLighting(night bool) {
	p := a.prefs.appearance
	p.DarkPanels, p.Theme = night, dayTheme
	if night {
		p.Theme = nightTheme
	}
	a.applyAppearance(p)
}

func (a *desktop) drawLighting(r rect, day bool) {
	c := &a.c
	base, edge, idle, hot := ink(0x112b47), ink(0x45627e), soft, ink(0x213f60)
	if day {
		base, edge, idle, hot = white, ink(0xb4cfe9), label, pale
	}
	c.box(r, base, edge, 8)
	for i, title := range [...]string{"白天", "夜间"} {
		night := i == 1
		id, tip, theme := "home-day", "白天 · 浅色终端与浅色监控、文件面板", dayTheme
		if night {
			id, tip, theme = "home-night", "夜间 · 石墨黑终端与深色监控、文件面板", nightTheme
		}
		cell := rect{r.x + 3 + i*76, r.y + 3, 76, 28}
		bg, fg := base, idle
		if a.prefs.Theme == theme && a.prefs.DarkPanels == night {
			bg, fg = blue, white
		} else if a.hot == id {
			bg = hot
		}
		c.box(cell, bg, bg, 6)
		x, y := cell.x+19, cell.y+14
		if night {
			c.dot(x, y, 7, fg)
			c.dot(x+3, y-3, 6, bg)
		} else {
			c.dot(x, y, 4, fg)
			for _, v := range [...][2]int{{0, -6}, {4, -4}, {6, 0}, {4, 4}, {0, 6}, {-4, 4}, {-6, 0}, {-4, -4}} {
				c.line(x+v[0], y+v[1], x+v[0]*3/2, y+v[1]*3/2, fg)
			}
		}
		c.text(rect{cell.x + 34, cell.y, 38, cell.h}, title, 13, bold, fg, left)
		a.area(id, cell, tip, func() { a.chooseLighting(night) })
	}
}
