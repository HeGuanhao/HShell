package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/remote"
)

func TestCustomIdle(t *testing.T) {
	z := newStudio(t)
	z.command(cmdIdleCustom)
	z.snap("idle-control")
	z.snap("full-idle-control")
	if z.value("minutes") != "30" || z.modal.neverIdle {
		t.Fatal("wrong initial value")
	}
	for _, bad := range []string{"", "3.2", "-8", "0", "10081", "7天"} {
		z.set("minutes", bad)
		z.click("apply", false)
		if z.modal == nil || !z.badNotice || z.prefs.IdleMinutes != 30 {
			t.Fatal(bad)
		}
	}
	z.set("minutes", "37")
	z.click("apply", false)
	if z.prefs.IdleMinutes != 37 || !z.checked(cmdIdleCustom) {
		t.Fatal("custom not selected")
	}
	z.savePrefs()
	if p, err := readPrefs(z.root); err != nil || p.IdleMinutes != 37 {
		t.Fatal(err, p.IdleMinutes)
	}
	z.command(cmdSettings)
	z.snap("settings-custom")
	z.click("idle-settings", false)
	z.click("never-idle", false)
	z.click("apply", false)
	if z.modal == nil || z.modal.kind != "settings" || z.modal.prefs.IdleMinutes != 0 || z.prefs.IdleMinutes != 37 {
		t.Fatal("idle escaped draft")
	}
	z.click("cancel", false)
	if z.prefs.IdleMinutes != 37 {
		t.Fatal("discard")
	}
	z.command(cmdIdleCustom)
	z.click("never-idle", false)
	z.click("apply", false)
	z.savePrefs()
	if p, err := readPrefs(z.root); err != nil || p.IdleMinutes != 0 {
		t.Fatal(err, p.IdleMinutes)
	}
	z.command(cmdIdleCustom)
	z.click("default-idle", false)
	z.click("apply", false)
	if z.prefs.IdleMinutes != 30 {
		t.Fatal("reset")
	}
}

// Exercise the menu against live old and new connections without shortening
// the production clock. One tab receives a command, the others remain idle.
func TestGlobalIdleWallClock(t *testing.T) {
	if os.Getenv("HSHELL_GLOBAL_IDLE_TEST") != "1" {
		t.Skip("opt-in two-minute global idle test")
	}
	z := newStudio(t)
	_, existing := z.launch()
	z.command(cmdGlobalTimeout)
	z.render()
	z.set("minutes", "1")
	start := time.Now()
	z.click("apply", false)
	open := func() *sessionTab {
		z.connect(existing.p, "", nil)
		tab := z.active
		z.wait("new session with global timeout", func() bool { return tab.online() && z.files.list.Path != "" })
		return tab
	}
	later, typing := open(), open()
	pumpUntil := func(until time.Time) {
		t.Helper()
		end := time.NewTimer(time.Until(until))
		defer end.Stop()
		for {
			select {
			case fn := <-z.work:
				fn()
			case <-end.C:
				return
			}
		}
	}
	pumpUntil(start.Add(22 * time.Second))
	z.set("command", "echo idle-test")
	z.sendCommand()
	z.wait("echo from active session", func() bool { return strings.Contains(typing.term.String(), "echo idle-test") })
	pumpUntil(start.Add(58 * time.Second))
	if !existing.online() || !later.online() || !typing.online() {
		t.Fatal("disconnected too soon")
	}
	z.wait("global timeout", func() bool { return existing.state == "closed" && later.state == "closed" })
	if !strings.Contains(existing.msg, "HS3017") || !strings.Contains(later.msg, "HS3017") || !typing.online() {
		t.Fatal("incorrect per-tab expiry", existing.msg, later.msg, typing.msg)
	}
	t.Logf("existing and subsequent idle sessions expired after %v, active session still online", time.Since(start).Round(time.Millisecond))
	z.command(cmdIdleBase + len(idleMinutes) - 1)
	z.savePrefs()
	unlimited := open()
	pumpUntil(time.Now().Add(62 * time.Second))
	if !typing.online() || !unlimited.online() {
		t.Fatal("never timeout did not cover both online and new sessions")
	}
	if p, err := readPrefs(z.root); err != nil || p.IdleMinutes != 0 {
		t.Fatal("never timeout was not persisted", err)
	}
	t.Log("both sessions remained online for another 62 seconds with timeout disabled")
}

func TestAdaptiveInterval(t *testing.T) {
	p := defaultPrefs()
	tab := &sessionTab{stats: &remote.Stats{}}
	for _, tc := range []struct {
		cost                               time.Duration
		disks, interfaces, processes, want int
	}{
		{100 * time.Millisecond, 4, 2, 50, 4},
		{time.Second, 0, 0, 0, 10},
		{3 * time.Second, 0, 0, 0, 15},
		{0, 52, 12, 77, 10},
		{0, 64, 64, 77, 15},
		{0, 3, 1, 2000, 10},
		{0, 3, 1, 8000, 15},
		{0, 3, 1, 999, 4},
	} {
		tab.stats.Disks = make([]remote.DiskDevice, tc.disks)
		tab.stats.Interfaces = make([]remote.NetworkDevice, tc.interfaces)
		tab.stats.ProcessTotal = tc.processes
		tab.sampleCost = tc.cost
		if got := p.sampleInterval(tab); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	tab.sampleCost = 3 * time.Second
	p.Interval = 3
	if p.sampleInterval(tab) != 3 {
		t.Fatal("custom interval overridden")
	}
	p.Interval = 4
	p.FixedInterval = true
	if p.sampleInterval(tab) != 4 {
		t.Fatal("fixed interval overridden")
	}
	tab.sampleError = "timed out"
	if p.sampleInterval(tab) != 30 {
		t.Fatal("missing error backoff")
	}
	p.Interval = 60
	if p.sampleInterval(tab) != 60 {
		t.Fatal("backoff shortened the configured interval")
	}
}
