package main

import (
	"slices"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/HeGuanhao/HShell/internal/testssh"
	"github.com/lxn/win"
)

func TestMonitorScopeScheduling(t *testing.T) {
	now := time.Now()
	current := &sessionTab{state: "online", sampleDue: now.Add(time.Second)}
	older := &sessionTab{state: "online", sampleDue: now.Add(-time.Second)}
	other := &sessionTab{state: "online", sampleDue: now}
	a := &desktop{prefs: defaultPrefs(), active: current, tabs: []*sessionTab{other, current, older}}
	if a.nextSample(now) != current || a.monitors(older) {
		t.Fatal("default scope must ignore background tabs")
	}
	a.prefs.MonitorAll = true
	if a.nextSample(now) != older || a.nextSample(current.sampleDue) != current {
		t.Fatal("expected oldest due tab with foreground priority")
	}
	a.monitorPolls = maxMonitorPolls - 1
	if a.nextSample(now) != current {
		t.Fatal("last slot not reserved for current terminal")
	}
	a.monitorPolls++
	if a.nextSample(now) != nil {
		t.Fatal("exceeded concurrent sample limit")
	}
	a.monitorPolls = 0
	older.sampling = true
	current.state = "closed"
	if a.nextSample(now) != other || a.canSample() {
		t.Fatal("closed foreground tab blocked other terminals or duplicated a poll")
	}
	a.active = nil
	if a.nextSample(now) != other {
		t.Fatal("home page stopped all-terminal monitoring")
	}
	a.hidden = true
	if a.nextSample(now) != nil {
		t.Fatal("minimized window still monitoring")
	}
	a.hidden, a.prefs.NoSidebar = false, true
	if a.nextSample(now) != nil {
		t.Fatal("hidden sidebar still monitoring")
	}
	a.prefs.NoSidebar, a.prefs.NoMonitor = false, true
	if a.nextSample(now) != nil {
		t.Fatal("disabled monitor still running")
	}
}

// Dispatch the real one-shot Windows timers without forcing a refresh.
func (z *studio) waitForMonitor(done func() bool) {
	z.t.Helper()
	const checkpoint = 917
	if win.SetTimer(z.hwnd, checkpoint, 7000, 0) == 0 {
		z.t.Fatal("checkpoint timer")
	}
	defer win.KillTimer(z.hwnd, checkpoint)
	for !done() {
		if z.nextMessage() <= 0 {
			z.t.Fatal("message loop stopped")
		}
		m := &z.message
		if m.Message == win.WM_TIMER && m.WParam == checkpoint {
			z.t.Fatal("monitor timeout, pending polls", z.monitorPolls)
		}
		win.TranslateMessage(m)
		win.DispatchMessage(m)
	}
}

func TestMonitorDiskChangeOnReturn(t *testing.T) {
	z := newStudio(t)
	z.prefs.Interval = 60
	z.prefs.DarkPanels = true
	server, first := z.launch()
	z.waitForMonitor(func() bool { return len(first.diskTraffic) > 0 })
	for range 4 {
		time.Sleep(20 * time.Millisecond)
		z.sample()
		z.wait("sample", func() bool { return !first.sampling })
	}
	previous := first.stats
	history := slices.Clone(first.diskTraffic)
	network := len(first.traffic)
	z.connect(first.p, "", nil)
	z.wait("other terminal", func() bool { return z.active.online() && z.active.stats != nil })
	server.DiskSequence.Store(2)
	z.activate(first)
	z.waitForMonitor(func() bool { return first.stats != previous })
	if first.stats.DiskIO.Ready || !first.stats.NetworkReady || len(first.traffic) != network+1 {
		t.Fatal("disk replacement must invalidate only the current disk reading")
	}
	if !slices.Equal(history, first.diskTraffic) {
		t.Fatalf("lost disk history after switch: %d -> %d, network: %d -> %d", len(history), len(first.diskTraffic), network, len(first.traffic))
	}
	start := time.Now()
	z.snap("monitor-disk-resampling")
	z.waitForMonitor(func() bool { return first.stats.DiskIO.Ready })
	if len(first.diskTraffic) != len(history)+1 || !slices.Equal(history, first.diskTraffic[:len(history)]) || time.Until(first.sampleDue) < 50*time.Second {
		t.Fatal("failed to append the recovered reading and resume the configured interval")
	}
	if !first.diskTraffic[len(history)].breakBefore || first.traffic[len(first.traffic)-1].breakBefore {
		t.Fatal("expected a gap only in the disk chart")
	}
	t.Logf("disk history kept %d points, recovered after %s", len(history), time.Since(start))
	z.snap("monitor-disk-recovered")
}

func TestMonitorScopeSessions(t *testing.T) {
	z := newStudio(t)
	z.prefs.Interval = 3
	first, a := z.launch()
	z.wait("first baseline", func() bool { return !a.sampling })
	second, err := testssh.Start(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	p := blank()
	p.Name, p.User, p.Host, p.Port = "测试环境 · Linux", "demo", "127.0.0.1", second.Port
	p, err = z.book.Save(profiles.Draft{Profile: p, Secret: second.Password, Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := z.book.Trust(p.Address(), "", second.Fingerprint); err != nil {
		t.Fatal(err)
	}
	z.connect(p, "", nil)
	b := z.active
	z.wait("second baseline", func() bool { return b.online() && b.stats != nil && !b.sampling })
	z.setLayout(2)
	z.click("monitor-items", false)
	z.click("scope-all", false)
	z.click("cancel", false)
	if z.prefs.MonitorAll || z.monitors(a) {
		t.Fatal("cancel changed scope")
	}
	z.waitForMonitor(func() bool { return len(b.traffic) > 0 })
	if first.Samples() != 1 || len(a.traffic) != 0 {
		t.Fatal("background tab sampled in current-only mode")
	}
	z.click("monitor-items", false)
	z.click("scope-all", false)
	z.snap("monitor-scope-all")
	z.click("apply", false)
	z.savePrefs()
	if saved, err := readPrefs(z.root); err != nil || !saved.MonitorAll {
		t.Fatal("scope not persisted", err)
	}
	z.waitForMonitor(func() bool { return len(a.traffic) >= 2 && len(b.traffic) >= 3 })
	if len(a.diskTraffic) < 2 || len(b.diskTraffic) < 3 || z.active != b || z.metricView(panelNetwork).stats != b.stats {
		t.Fatal("background history or foreground detail view lost")
	}
	t.Logf("all terminals, SSH sample counts %d/%d", first.Samples(), second.Samples())
	previous, due := a.stats, a.sampleDue
	z.activate(a)
	if a.sampling || a.sampleDue != due || z.metricView(panelNetwork).stats != previous {
		t.Fatal("switching tabs restarted a fresh poll")
	}
	z.click("monitor-items", false)
	z.click("scope-current", false)
	z.click("apply", false)
	count := second.Samples()
	b.sampleDue = time.Time{}
	z.waitForMonitor(func() bool { return a.stats != previous })
	if second.Samples() != count || b.sampling || z.monitors(b) {
		t.Fatal("background polling did not stop")
	}
	z.savePrefs()
	if saved, err := readPrefs(z.root); err != nil || saved.MonitorAll {
		t.Fatal("current-only mode not restored", err)
	}
}

func TestMonitorScopeLifecycle(t *testing.T) {
	z := newStudio(t)
	z.prefs.MonitorAll, z.prefs.Interval = true, 60
	_, first := z.launch()
	for range maxMonitorPolls + 1 {
		z.connect(first.p, "", nil)
	}
	z.activate(nil) // All the new connections will become ready in the background.
	z.wait("independent background baselines", func() bool {
		for _, tab := range z.tabs {
			if tab.stats == nil || tab.sampling {
				return false
			}
		}
		return true
	})
	z.activate(first)
	before := first.stats
	z.queueMonitorRefresh(0)
	closing := z.tabs[1]
	if z.monitorPolls != maxMonitorPolls || !first.sampling || !closing.sampling {
		t.Fatal("unexpected poll order or concurrency", z.monitorPolls)
	}
	// Interrupt before UI delivery. Neither the closed tab nor the hidden
	// monitor should accept results or start work for the remaining tabs.
	z.closeTab(closing, false)
	z.toggleSidebar()
	z.wait("paused poll completion", func() bool { return z.monitorPolls == 0 })
	if closing.stats != nil || first.stats != before || z.nextSample(time.Now()) != nil {
		t.Fatal("stale result after closing or hiding")
	}
	// Two forced loopback samples may share a clock tick. Check the actual
	// snapshot replacement here. The periodic test above checks both rates.
	snapshots := make(map[*sessionTab]*remote.Stats)
	for _, tab := range z.tabs {
		snapshots[tab] = tab.stats
	}
	z.toggleSidebar()
	z.queueMonitorRefresh(0)
	z.wait("resume all", func() bool { return z.monitorPolls == 0 })
	for _, tab := range z.tabs {
		if !tab.online() || tab.stats == nil || tab.stats == snapshots[tab] || tab.sampleError != "" {
			t.Fatal("missing resumed sample", tab.state, tab.sampleError)
		}
	}
}
