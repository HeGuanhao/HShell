package main

import (
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/testssh"
	"github.com/lxn/win"
)

func guardWire(t *testing.T, srv *testssh.Server) (func(string), func()) {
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
	return check, silent
}

// testssh is a memory-only echo service. It never executes these strings.
func TestCommandGuardWire(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	check, silent := guardWire(t, srv)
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

func TestPasteGuardWire(t *testing.T) {
	z := newStudio(t)
	srv, tab := z.launch()
	check, silent := guardWire(t, srv)
	z.fileFocus = false
	z.focus("terminal")
	prompt := func(line string) {
		z.feed(tab, []byte("\x1b[2J\x1b[H$ "+line))
	}
	count, allow := 0, false
	z.confirmRisk = func(title, msg string) bool {
		if title != "危险命令确认" || !strings.Contains(msg, "一级目录") {
			t.Fatalf("unexpected paste prompt %q %q", title, msg)
		}
		count++
		return allow
	}
	want := func(n int) {
		t.Helper()
		if count != n {
			t.Fatalf("got %d confirmations, want %d", count, n)
		}
	}
	prompt("")
	z.pasteText("pwd\r\nls /tmp\ncat\t/etc/hosts\r")
	check("pwd\rls /tmp\rcat\t/etc/hosts\r")
	z.pasteText("echo\tok")
	check("echo\tok")
	z.press('C', z.hwnd, cvt.ModCtrl)
	check("\x03")
	prompt("")
	z.feed(tab, []byte("\x1b[?2004h"))
	z.pasteText("echo 'rm -rf /'\nrm -rf /work/tmp\nrm -f /README\n")
	check("\x1b[200~echo 'rm -rf /'\rrm -rf /work/tmp\rrm -f /README\r\x1b[201~")
	z.feed(tab, []byte("\x1b[?2004l"))
	want(0)

	// A single decision covers all commands, including the unfinished tail.
	const multi = "pwd\r\nrm -rf /tmp\nrmdir /projects"
	prompt("")
	z.pasteText(multi)
	want(1)
	silent()
	allow = true
	z.pasteText(multi)
	check("pwd\rrm -rf /tmp\rrmdir /projects")
	want(2)
	prompt("rmdir /projects")
	z.press(win.VK_RETURN, z.hwnd, 0)
	check("\r")
	want(2)
	allow = false
	prompt("rmdir /projects")
	z.press(win.VK_RETURN, z.hwnd, 0)
	want(3)
	silent()

	// A changed command or local edit must not inherit a previous approval.
	for i, line := range []string{"rm -r /other", "rmdir /projects"} {
		allow = true
		prompt("")
		z.pasteText(multi)
		check("pwd\rrm -rf /tmp\rrmdir /projects")
		if i == 1 {
			z.character(' ')
			check(" ")
		}
		allow = false
		prompt(line)
		z.press(win.VK_RETURN, z.hwnd, 0)
		want(5 + 2*i)
		silent()
		z.press('C', z.hwnd, cvt.ModCtrl)
		check("\x03")
	}
	// A single pasted line without a newline is still editable until Enter.
	prompt("")
	z.pasteText("rm -r /app")
	check("rm -r /app")
	want(7)
	z.press(win.VK_RETURN, z.hwnd, 0)
	want(8)
	silent()
	z.press('C', z.hwnd, cvt.ModCtrl)
	check("\x03")

	// Text pasted into a full-screen editor is not a shell submission.
	z.feed(tab, []byte("\x1b[?1049h"))
	z.pasteText("rm -rf /\n")
	check("rm -rf /\r")
	z.feed(tab, []byte("\x1b[?1049l"))
	want(8)

	// The visible path may only be a prefix of the already submitted input.
	prompt("")
	z.pasteText("rm -rf /work/cache")
	check("rm -rf /work/cache")
	prompt("rm -rf /work")
	z.press(win.VK_RETURN, z.hwnd, 0)
	want(8)
	check("\r")
	prompt("")
	z.pasteText("rm -rf /work")
	check("rm -rf /work")
	prompt("rm -rf /")
	z.press(win.VK_RETURN, z.hwnd, 0)
	want(9)
	silent()
	z.press('C', z.hwnd, cvt.ModCtrl)
	check("\x03")
	z.feed(tab, []byte("\x1b[2J\x1b[Hcustom prompt > "))
	z.pasteText("rm -rf /work\npwd\n")
	want(10)
	silent()
	prompt("")
	z.pasteText("echo ")
	check("echo ")
	z.pasteText("rm -rf /work\n")
	want(10)
	check("rm -rf /work\r")
}
