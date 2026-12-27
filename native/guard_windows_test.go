package main

import (
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/lxn/win"
)

// testssh is a memory-only echo service. It never executes these strings.
func TestCommandGuardWire(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	check := func(want string) {
		t.Helper()
		var received string
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for len(received) < len(want) {
			select {
			case s := <-srv.Inputs:
				received += s
			case <-timer.C:
				t.Fatalf("received %q, want %q", received, want)
			}
		}
		if received != want {
			t.Fatalf("wire received %q, want %q", received, want)
		}
	}
	silent := func() {
		t.Helper()
		select {
		case s := <-srv.Inputs:
			t.Fatalf("unexpected input %q", s)
		case <-time.After(70 * time.Millisecond):
		}
	}
	const sample = "sudo rm -rf /"
	const secret = "fixture_Secret_123"
	count := 0
	allow := false
	z.confirmRisk = func(title, msg string) bool {
		if title != "危险命令确认" || !strings.Contains(msg, login(tab.p)) || strings.Contains(msg, secret) || strings.Contains(msg, sample) {
			t.Fatalf("bad risk prompt %q %q", title, msg)
		}
		count++
		return allow
	}
	cmd := "TOKEN=" + secret + " " + sample
	z.set("command", cmd)
	z.sendCommand()
	if count != 1 || z.value("command") != cmd || len(tab.history.lines) != 0 {
		t.Fatal("cancel committed command")
	}
	z.pasteText("echo " + secret + "\r\n" + sample + "\n")
	if count != 2 {
		t.Fatal("multiline bypassed guard")
	}
	silent()
	z.set("command", "")
	z.fileFocus = false
	z.focus("terminal")
	z.pasteText(sample)
	check(sample)
	for _, k := range []int{win.VK_RETURN, 'M', 'J'} {
		var mod cvt.KeyMod
		if k != win.VK_RETURN {
			mod = cvt.ModCtrl
		}
		z.press(k, z.hwnd, mod)
	}
	z.character('\r')
	if count != 6 {
		t.Fatal("enter variants", count)
	}
	silent()
	allow = true
	z.press(win.VK_RETURN, z.hwnd, 0)
	check("\r")
	if count != 7 || len(tab.history.lines) != 0 {
		t.Fatal("confirmation must apply once per submission")
	}
	allow = false
	z.feed(tab, []byte("\x1b[2J\x1b[H$ "))
	for _, r := range "rm -rf /" {
		z.character(uint16(r))
		check(string(r))
	}
	z.press(win.VK_RETURN, z.hwnd, 0)
	if count != 8 {
		t.Fatal("rapid typing missed before echo")
	}
	z.press('C', z.hwnd, cvt.ModCtrl)
	check("\x03")
	z.feed(tab, []byte("\x1b[2J\x1b[Hdemo@linux:~$ "+sample+"\x1b[4D"))
	z.press(win.VK_RETURN, z.hwnd, 0)
	if count != 9 {
		t.Fatal("history recall with cursor moved", tab.visibleCommand())
	}
	silent()

	z.feed(tab, []byte("\x1b[2J\x1b[H$ "))
	z.set("command", "echo 'rm -rf /'")
	z.sendCommand()
	check("echo 'rm -rf /'\r")
	if count != 9 {
		t.Fatal("echo example alerted")
	}
	z.set("command", sample)
	z.confirmRisk = func(_, _ string) bool {
		z.feed(tab, []byte("\x1b[2J\x1b[Hdifferently edited"))
		return true
	}
	z.sendCommand()
	if z.value("command") != sample || len(tab.history.lines) != 1 {
		t.Fatal("stale confirmation submitted")
	}
	silent()
	z.confirmRisk = func(_, _ string) bool { return true }
	z.sendCommand()
	check(sample + "\r")
	if z.value("command") != "" || len(tab.history.lines) != 2 {
		t.Fatal("approved command was not submitted")
	}
}

func TestGuardWrappedPrompt(t *testing.T) {
	tab := newSession(profiles.Profile{}, 16, 5, 100)
	defer tab.close()
	tab.term.Write([]byte("demo@host:~$ sudo rm -rf /"))
	if got := tab.visibleCommand(); got != "sudo rm -rf /" {
		t.Fatalf("wrapped command %q", got)
	}
	tab.term.Write([]byte("\x1b[?1049h$ rm -rf /"))
	if tab.visibleCommand() != "" {
		t.Fatal("alt screen editor content was treated as a prompt")
	}
}
