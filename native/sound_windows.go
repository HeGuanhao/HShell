package main

import (
	"slices"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/lxn/win"
)

type soundCue uint8

const (
	noSound soundCue = iota
	soundDone
	soundProblem
	soundLost
	soundOnline
	soundRestored
	soundCopy
	soundBell
	soundWait
	cueCount
)

func (s soundCue) priority() int {
	switch s {
	case soundProblem, soundLost:
		return 3
	case soundDone:
		return 2
	case soundOnline, soundRestored, soundWait:
		return 1
	}
	return 0
}

type soundPrefs struct {
	Wait                                              bool
	Muted                                             bool
	Volume, MinSeconds                                int
	Done, Problem, Lost, Online, Restored, Copy, Bell bool
}

var soundVolumes = []int{10, 20, 35, 50, 70, 85, 100}
var soundThresholds = []int{0, 3, 10, 30, 60, 300}

func defaultSounds() soundPrefs {
	return soundPrefs{Volume: 35, Done: true, Problem: true, Lost: true, Wait: true}
}

func (p *soundPrefs) normalize() {
	if !slices.Contains(soundVolumes, p.Volume) {
		p.Volume = defaultSounds().Volume
	}
	if !slices.Contains(soundThresholds, p.MinSeconds) {
		p.MinSeconds = 0
	}
}

func (p *soundPrefs) flag(c soundCue) *bool {
	switch c {
	case soundDone:
		return &p.Done
	case soundProblem:
		return &p.Problem
	case soundLost:
		return &p.Lost
	case soundOnline:
		return &p.Online
	case soundRestored:
		return &p.Restored
	case soundCopy:
		return &p.Copy
	case soundBell:
		return &p.Bell
	case soundWait:
		return &p.Wait
	}
	return nil
}

type notificationSounds struct {
	player soundPlayer
	last   [cueCount]time.Time
	batch  soundBatch
}

func (a *desktop) playNotification(r soundRequest) {
	if !playWave(r.wave()) && r.preview {
		a.post(func() {
			if a.modal != nil && a.modal.kind == "sounds" {
				a.problem(diag.Sound, "无法播放试听音，请检查 Windows 音频设备")
			}
		})
	}
}

// Only the UI thread reads settings, timers or session state. In particular
// no callback is queued for an individual BEL byte or progress update.
func (a *desktop) notify(c soundCue) {
	p := &a.prefs.Sound
	if p.Muted || a.closing || a.exiting || c == noSound || !*p.flag(c) {
		return
	}
	if d := a.modal; d != nil && d.kind == "sounds" && d.prefs.Sound.Muted {
		return
	}
	now := time.Now()
	if a.sounds.throttled(c, now) {
		return
	}
	a.sounds.player.submit(soundRequest{cue: c, volume: p.Volume})
}

func (s *notificationSounds) throttled(c soundCue, now time.Time) bool {
	// One limit across all tabs, including during reconnect-all.
	gap := time.Duration(0)
	switch c {
	case soundBell:
		gap = 3 * time.Second
	case soundCopy:
		gap = 250 * time.Millisecond
	case soundLost, soundOnline, soundRestored, soundWait:
		gap = 2 * time.Second
	}
	if now.Sub(s.last[c]) < gap {
		return true
	}
	s.last[c] = now
	return false
}

func (a *desktop) applySounds(p soundPrefs) {
	p.normalize()
	if a.prefs.Sound == p {
		return
	}
	a.prefs.Sound = p
	a.sounds.player.clear()
	if p.Muted {
		a.cancelBatchSound()
	}
	win.SetTimer(a.hwnd, prefsTimer, 450, 0)
	a.invalidate()
}

func (a *desktop) toggleMute() {
	p := a.prefs.Sound
	p.Muted = !p.Muted
	a.applySounds(p)
}

// Only signal completed, user-initiated operations with a known outcome.
// Remote terminal output and background refreshes never trigger this cue.
func (a *desktop) completedWait(elapsed time.Duration, err error) {
	if err == nil && elapsed >= 3*time.Second {
		a.notify(soundWait)
	}
}

const batchQuiet = 350 * time.Millisecond

// A batch covers the global transfer queue. Wait for a short quiet period
// after the last result so even very small consecutive files give one cue.
// Progress reaching 100% is not proof of a successful verification/rename.
type soundBatch struct {
	started, due        time.Time
	failed, interrupted bool
}

func (b *soundBatch) record(state string, busy bool, now time.Time) {
	if state == "queued" {
		if b.started.IsZero() {
			b.started = now
		}
		b.due = time.Time{}
		return
	}
	if b.started.IsZero() {
		return
	}
	switch state {
	case "failed", "unknown", "cleanup":
		b.failed = true
	case "cancelled", "paused":
		b.interrupted = true
	case "done":
	default:
		return
	}
	if !busy {
		b.due = now.Add(batchQuiet)
	}
}

func (b soundBatch) result(minSeconds int) soundCue {
	if b.due.IsZero() {
		return noSound
	}
	if b.failed {
		return soundProblem
	}
	if b.interrupted || b.due.Sub(b.started)-batchQuiet < time.Duration(minSeconds)*time.Second {
		return noSound
	}
	return soundDone
}

func (a *desktop) transferSound(state string) {
	if state == "running" || a.closing {
		return
	}
	b := &a.sounds.batch
	if state == "queued" && !b.due.IsZero() {
		win.KillTimer(a.hwnd, soundTimer)
	}
	b.record(state, state != "queued" && a.pendingCount() != 0, time.Now())
	if !b.due.IsZero() {
		p := &a.prefs.Sound
		c := b.result(p.MinSeconds)
		if p.Muted || c == noSound || !*p.flag(c) {
			*b = soundBatch{}
			return
		}
		a.flushBatchSound()
	}
}

func (a *desktop) flushBatchSound() {
	b := &a.sounds.batch
	if b.due.IsZero() {
		return
	}
	// KillTimer cannot remove a WM_TIMER already in the message queue.
	if remaining := time.Until(b.due); remaining > 0 {
		ms := uint32((remaining + time.Millisecond - 1) / time.Millisecond)
		if win.SetTimer(a.hwnd, soundTimer, ms, 0) != 0 {
			return
		}
	}
	c := b.result(a.prefs.Sound.MinSeconds)
	*b = soundBatch{}
	a.notify(c)
}

func (a *desktop) cancelBatchSound() {
	if !a.sounds.batch.due.IsZero() {
		win.KillTimer(a.hwnd, soundTimer)
		a.sounds.batch = soundBatch{}
	}
}
