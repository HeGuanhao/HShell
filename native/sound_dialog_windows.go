package main

import "strconv"

var soundLabels = [cueCount]struct{ id, title, detail string }{
	soundDone:     {"done", "传输完成", "上传、下载或打包成功，整批只响一次"},
	soundProblem:  {"problem", "传输异常", "传输失败、结果未知或清理失败"},
	soundLost:     {"lost", "意外断开", "SSH 连接中断，主动断开时不响"},
	soundOnline:   {"online", "连接成功", "新建 SSH 会话并进入终端"},
	soundRestored: {"restored", "重连成功", "原标签重新连上服务器"},
	soundCopy:     {"copy", "复制成功", "选区或文本已写入剪贴板"},
	soundBell:     {"bell", "终端响铃", "当前标签收到 BEL，每 3 秒最多一次"},
	soundWait:     {"wait", "耗时操作完成", "保存、删除或更新包下载成功，至少 3 秒"},
}

func soundMenu() group {
	items := []entry{{cmdMute, "全部静音(&M)"}, {cmdSounds, "音量与试听…"}}
	for c := soundDone; c < cueCount; c++ {
		if c == soundDone || c == soundLost || c == soundCopy {
			items = append(items, entry{})
		}
		items = append(items, entry{cmdSoundBase + int(c), soundLabels[c].title})
	}
	return group{"声音(&N)", items}
}

func menuCue(id int) soundCue {
	if id > cmdSoundBase && id < cmdSoundBase+int(cueCount) {
		return soundCue(id - cmdSoundBase)
	}
	return noSound
}

func (a *desktop) soundDialog() {
	d := &popup{kind: "sounds", title: "声音与通知", icon: "Volume2", prefs: a.prefs}
	if parent := a.modal; parent != nil && parent.kind == "settings" {
		d.parent = parent
		d.prefs = parent.prefs
	}
	a.display(d, "terminal")
}

func durationLabel(seconds int) string {
	switch {
	case seconds == 0:
		return "不限时长"
	case seconds >= 60:
		return "至少 " + strconv.Itoa(seconds/60) + " 分钟"
	default:
		return "至少 " + strconv.Itoa(seconds) + " 秒"
	}
}

func (a *desktop) drawSounds(r rect) {
	d, c := a.modal, &a.c
	p := &d.prefs.Sound
	icon, tint := "Volume2", blue
	if p.Muted {
		icon, tint = "VolumeX", label
	}
	card := rect{r.x, r.y + 2, 150, 52}
	bg := pale
	if p.Muted {
		bg = panel
	}
	c.box(card, bg, bg, 6)
	c.symbol(rect{card.x + 13, card.y + 17, 18, 18}, icon, tint)
	mute := a.check("sound-mute", rect{card.x + 43, card.y, card.w - 43, card.h}, "全部静音", &p.Muted)
	mute.rect = card
	mute.click = func() {
		p.Muted = !p.Muted
		if p.Muted {
			a.sounds.player.clear()
		}
		a.invalidate()
	}
	var volumes []string
	for _, v := range soundVolumes {
		volumes = append(volumes, strconv.Itoa(v)+"%")
	}
	a.selectBox(rect{r.x + 168, r.y, 135, 55}, "sound-volume", "提示音量", strconv.Itoa(p.Volume)+"%", volumes, func(i int) { p.Volume = soundVolumes[i] })
	var thresholds []string
	for _, v := range soundThresholds {
		thresholds = append(thresholds, durationLabel(v))
	}
	a.selectBox(rect{r.x + 321, r.y, r.w - 321, 55}, "sound-threshold", "传输成功时提醒", durationLabel(p.MinSeconds), thresholds, func(i int) { p.MinSeconds = soundThresholds[i] })

	top := r.y + 71
	h := min(39, (r.h-105)/int(cueCount-1))
	c.box(rect{r.x, top, r.w, h * int(cueCount-1)}, white, border, 6)
	for cue := soundDone; cue < cueCount; cue++ {
		row := soundLabels[cue]
		y := top + int(cue-1)*h
		if cue > soundDone {
			c.fill(rect{r.x + 13, y, r.w - 26, 1}, faint)
		}
		a.check("sound-"+row.id, rect{r.x + 16, y + 1, 114, h - 2}, row.title, p.flag(cue))
		c.text(rect{r.x + 137, y, r.w - 224, h}, row.detail, 12, normal, label, left)
		var preview func()
		if !p.Muted {
			preview = func() {
				a.sounds.player.submit(soundRequest{cue: cue, volume: p.Volume, preview: true})
			}
		}
		a.link("preview-"+row.id, rect{r.right() - 75, y + (h-28)/2, 65, 28}, "试听", "Play", blue, preview)
	}
	hint := "试听只播放提示音。上传和下载暂停或取消时保持安静。"
	if d.parent != nil {
		hint = "点击「确定」返回偏好设置，再点「应用」保存。"
	}
	if p.Muted {
		hint = "已静音。取消勾选后可以试听，原有各项开关会保留。"
	}
	c.text(rect{r.x, top + h*int(cueCount-1) + 4, r.w, 26}, hint, 12, normal, label, left)
}
