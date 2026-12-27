package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/remote"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/lxn/win"
)

// Capture event IDs, not the system clipboard or user's audio device.
func (z *studio) captureSounds() func(...soundCue) {
	var got []soundCue
	z.sounds.player.play = func(r soundRequest) { got = append(got, r.cue) }
	return func(want ...soundCue) {
		z.t.Helper()
		waitAudio(z.t, &z.sounds.player)
		if len(got) != len(want) {
			z.t.Fatalf("sounds %v, want %v", got, want)
		}
		for i, c := range want {
			if got[i] != c {
				z.t.Fatalf("sounds %v, want %v", got, want)
			}
		}
		got = nil
	}
}

func TestSoundMenu(t *testing.T) {
	z := newStudio(t)
	expect := z.captureSounds()
	if z.press('N', z.hwnd, cvt.ModAlt) {
		t.Fatal("blocked menu mnemonic")
	}
	old := z.prefs
	for c := soundDone; c < cueCount; c++ {
		id := cmdSoundBase + int(c)
		prev := z.checked(id)
		if prev != (c == soundDone || c == soundLost || c == soundProblem || c == soundWait) {
			t.Fatal("default sound", c)
		}
		win.SendMessage(z.hwnd, win.WM_COMMAND, uintptr(id), 0)
		if z.checked(id) == prev {
			t.Fatal("menu did not toggle", c)
		}
		z.command(id)
	}
	if z.prefs != old {
		t.Fatal("changed unrelated settings")
	}
	z.command(cmdMute)
	if !z.checked(cmdMute) {
		t.Fatal("mute not checked")
	}
	checked := false
	for i, group := range groups {
		if len(group.items) > 0 && group.items[0].id == cmdMute {
			menu := win.GetSubMenu(z.menuHandle, int32(i))
			win.SendMessage(z.hwnd, win.WM_INITMENUPOPUP, uintptr(menu), uintptr(i))
			state, _, _ := user.NewProc("GetMenuState").Call(uintptr(menu), cmdMute, 0)
			checked = uint32(state) != ^uint32(0) && state&menuChecked != 0
		}
	}
	if !checked {
		t.Fatal("native mute item not checked")
	}
	z.notify(soundDone)
	z.notify(soundProblem)
	z.notify(soundLost)
	expect()
	z.savePrefs()
	if got, e := readPrefs(z.root); e != nil || got != z.prefs {
		t.Fatal("mute not saved", got, e)
	}
	z.click("mute", false)
	if z.checked(cmdMute) || z.prefs != old {
		t.Fatal("status bar unmute")
	}
	z.pointer(win.WM_RBUTTONUP, z.w-267, z.h-12)
	if z.modal == nil || z.modal.kind != "sounds" {
		t.Fatal("status bar sound menu")
	}
	z.click("sound-mute", false)
	z.snap("sound-muted")
	for _, area := range z.areas {
		if area.id == "preview-done" {
			t.Fatal("audition enabled while muted")
		}
	}
	z.notify(soundLost)
	expect()
	z.click("cancel", false)
	if z.prefs != old {
		t.Fatal("cancel changed settings")
	}
	z.command(cmdSounds)
	for c := soundDone; c < cueCount; c++ {
		z.click("preview-"+soundLabels[c].id, false)
		expect(c)
	}
	if z.prefs != old || len(z.tabs) != 0 || len(z.transfers) != 0 || z.clipboard.s != "" {
		t.Fatal("preview changed settings or performed action")
	}
	z.click("sound-bell", false)
	z.modal.prefs.Sound.Volume = 20
	z.modal.prefs.Sound.MinSeconds = 60
	z.click("apply", false)
	if !z.prefs.Sound.Bell || z.prefs.Sound.MinSeconds != 60 || z.prefs.Sound.Volume != 20 {
		t.Fatal("lost changes")
	}
	z.command(cmdSettings)
	z.click("disable-monitor", false)
	z.click("settings-sounds", false)
	z.click("sound-mute", false)
	z.click("dialog-close", false)
	if z.modal.kind != "settings" || z.modal.prefs.Sound.Muted || !z.modal.prefs.NoMonitor {
		t.Fatal("nested cancel lost parent preferences")
	}
	z.click("settings-sounds", false)
	z.click("sound-defaults", false)
	z.click("apply", false)
	if z.modal.kind != "settings" || z.prefs.Sound.Volume != 20 {
		t.Fatal("premature commit")
	}
	z.click("apply", false)
	if z.prefs.Sound != defaultSounds() || !z.prefs.NoMonitor {
		t.Fatal("nested apply")
	}
}

func TestSoundWait(t *testing.T) {
	z := newStudio(t)
	expect := z.captureSounds()
	z.completedWait(3*time.Second-time.Nanosecond, nil)
	z.completedWait(time.Minute, os.ErrPermission)
	expect()
	z.completedWait(3*time.Second, nil)
	z.completedWait(time.Minute, nil)
	expect(soundWait)
	z.command(cmdSoundBase + int(soundWait))
	z.sounds.last[soundWait] = time.Time{}
	z.completedWait(time.Minute, nil)
	expect()
	z.command(cmdMute)
	z.command(cmdSoundBase + int(soundWait))
	z.completedWait(time.Minute, nil)
	expect()
}
func TestSoundPreviewAndDPI(t *testing.T) {
	z := newStudio(t)
	if os.Getenv("HSHELL_SNAPSHOT_DIR") != "" {
		_, sess := z.launch()
		z.prefs.Bottom = 198
		z.dimensions(1364, 840, 96)
		z.previewData(sess)
		z.feed(sess, []byte(exampleSyntax))
		z.mx, z.my = 0, 0
	}
	z.command(cmdSounds)
	z.snap("full-sound")
	for _, dpi := range []int{96, 120, 144, 168, 192} {
		z.dimensions(860, 530, dpi)
		for i, area := range z.areas {
			if area.rect.cut(z.loc.modal) != area.rect {
				t.Fatal("clipped", dpi, area.id)
			}
			for _, other := range z.areas[:i] {
				if overlap := area.rect.cut(other.rect); overlap.w > 0 && overlap.h > 0 {
					t.Fatal("overlap", dpi, area.id, other.id)
				}
			}
		}
		if dpi == 144 {
			z.snap("sound-compact")
		}
	}
}

func TestSoundSessionAndBell(t *testing.T) {
	z := newStudio(t)
	expect := z.captureSounds()
	p := &z.prefs.Sound
	p.Online, p.Restored, p.Bell, p.Copy = true, true, true, true
	server, s := z.launch()
	expect(soundOnline)
	z.feed(s, []byte("\x1b]0;title\x07\x1b]52;c;aGVsbG8=\x07"))
	expect()
	z.feed(s, bytes.Repeat([]byte{7}, 8192))
	z.feed(s, []byte{7})
	expect(soundBell)
	z.sounds.last[soundBell] = time.Time{}
	other := newSession(s.p, 30, 15, 500)
	other.state = "online"
	z.feed(other, []byte{7})
	other.close()
	expect()
	z.feed(s, []byte("\x1b[2J\x1b[Hdemo"))
	s.selection, s.start, s.end = true, uv.Pos(0, 0), uv.Pos(3, 0)
	z.finishSelection(true)
	z.copy("demo")
	if z.clipboard.s != "demo" {
		t.Fatal("copy failed")
	}
	expect(soundCopy)
	z.remote.Stop(s.id)
	z.wait("manual disconnect", func() bool { return s.state == "closed" })
	expect()
	z.reconnect(s, false)
	z.wait("reconnect", func() bool { return z.active.online() })
	expect(soundRestored)
	server.Drop()
	z.wait("unplanned disconnect", func() bool { return z.active.state == "closed" })
	expect(soundLost)
	z.sounds.last[soundLost] = time.Time{}
	p.Restored = false
	z.reconnect(z.active, false)
	z.wait("ready", func() bool { return z.active.online() })
	if err := z.remote.Input(z.active.id, "\x04"); err != nil {
		t.Fatal(err)
	}
	z.wait("normal exit", func() bool { return z.active.state == "closed" })
	expect()
}

func (z *studio) awaitBatch() {
	z.t.Helper()
	if z.sounds.batch.due.IsZero() {
		z.t.Fatal("no transfer alert scheduled")
	}
	timeout := time.Now().Add(3 * time.Second)
	for !z.sounds.batch.due.IsZero() {
		if time.Now().After(timeout) {
			z.t.Fatal("notification timer not delivered")
		}
		var msg win.MSG
		if win.PeekMessage(&msg, z.hwnd, win.WM_TIMER, win.WM_TIMER, win.PM_REMOVE) {
			if msg.Message == win.WM_TIMER && msg.WParam == soundTimer {
				win.DispatchMessage(&msg)
			}
		} else {
			time.Sleep(time.Millisecond)
		}
	}
}

func TestSoundSFTP(t *testing.T) {
	z := newStudio(t)
	expect := z.captureSounds()
	_, s := z.launch()
	tmp := t.TempDir()
	file, dest := filepath.Join(tmp, "示例.txt"), filepath.Join(tmp, "回读.txt")
	data := bytes.Repeat([]byte("不可提前报完成\r\n"), 4096)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	z.upload([]string{file})
	z.wait("upload", func() bool { return len(z.transfers) == 1 && z.pendingCount() == 0 })
	if z.transfers[0].State != "done" {
		t.Fatal(z.transfers[0])
	}
	z.awaitBatch()
	expect(soundDone)
	download := func(index int, state string) {
		t.Helper()
		if err := z.remote.Download(s.id, "/home/demo/示例.txt", dest); err != nil {
			t.Fatal(err)
		}
		z.wait("download", func() bool { return len(z.transfers) == index && z.pendingCount() == 0 })
		if z.transfers[0].State != state {
			t.Fatal(z.transfers[0])
		}
		z.awaitBatch()
	}
	download(2, "done")
	expect(soundDone)
	download(3, "failed")
	expect(soundProblem)
	if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, data) {
		t.Fatal("download or no-overwrite failure", err)
	}
}

func TestSoundQueueAndMute(t *testing.T) {
	z := newStudio(t)
	expect := z.captureSounds()
	step := func(id, state string) {
		z.transfer("tab", remote.Transfer{ID: id, Name: id, State: state, Completed: 100, Total: 100})
	}
	step("1", "queued")
	step("1", "running")
	if !z.sounds.batch.due.IsZero() {
		t.Fatal("100% does not imply done")
	}
	step("1", "done")
	step("2", "queued")
	win.SendMessage(z.hwnd, win.WM_TIMER, soundTimer, 0)
	expect()
	step("2", "done")
	z.awaitBatch()
	expect(soundDone)
	step("3", "queued")
	step("4", "queued")
	step("3", "unknown")
	step("4", "done")
	z.awaitBatch()
	expect(soundProblem)
	step("5", "queued")
	step("5", "done")
	z.command(cmdMute)
	z.command(cmdMute)
	win.SendMessage(z.hwnd, win.WM_TIMER, soundTimer, 0)
	step("6", "queued")
	step("6", "cancelled")
	step("7", "queued")
	step("7", "paused")
	step("7", "done")
	if z.sounds.batch != (soundBatch{}) {
		t.Fatal("stale/cancelled sound still armed")
	}
	expect()
	z.visibility(false)
	step("8", "queued")
	step("8", "done")
	z.awaitBatch()
	expect(soundDone)
	z.visibility(true)
	z.command(cmdSoundBase + int(soundProblem))
	step("9", "queued")
	step("10", "queued")
	step("9", "failed")
	step("10", "done")
	if z.sounds.batch != (soundBatch{}) {
		t.Fatal("disabled failure must not become a success")
	}
	expect()
}

func TestSoundBusyDevice(t *testing.T) {
	z := newStudio(t)
	_, tab := z.launch()
	started, release := make(chan soundCue, 2), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	z.sounds.player.play = func(r soundRequest) { started <- r.cue; <-release }
	z.notify(soundDone)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}
	z.notify(soundProblem)
	tab.term.SendText("echo-during-playback\r")
	z.wait("SSH echo while audio blocked", func() bool { return strings.Contains(tab.term.String(), "echo-during-playback") })
	z.render()
	z.command(cmdMute)
	unblock()
	waitAudio(t, &z.sounds.player)
	if len(started) != 0 || !z.prefs.Sound.Muted {
		t.Fatal("a queued sound survived muting")
	}
}

func TestSoundDialogResources(t *testing.T) {
	z := newStudio(t)
	loop := func(n int) {
		for range n {
			z.command(cmdSounds)
			z.render()
			z.dismissOrBack()
			z.render()
		}
		z.drain()
		runtime.GC()
	}
	loop(5)
	before := readFootprint()
	loop(100)
	after := readFootprint()
	t.Logf("100 sound dialogs: before %s after %s", before, after)
	if after.gdi > before.gdi+4 || after.objects > before.objects+2 || after.handles > before.handles+10 {
		t.Fatal("dialog resource growth")
	}
}
