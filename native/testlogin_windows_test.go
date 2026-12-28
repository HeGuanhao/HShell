package main

import (
	"strconv"
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/testssh"
)

func TestConnectionButton(t *testing.T) {
	z := newStudio(t)
	s, err := testssh.Start(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	z.click("new", false)
	editor := z.modal
	z.click("test-connection", false)
	if z.modal != editor || !z.badNotice {
		t.Fatal("validation lost editor")
	}
	z.set("host", "127.0.0.1")
	z.set("port", strconv.Itoa(s.Port))
	z.set("user", "demo")
	z.set("name", "未保存的连接")
	z.set("group", "待验证")
	z.set("secret", "incorrect")
	start := func() {
		z.click("test-connection", false)
		z.wait("test host key", func() bool { return z.modal != nil && z.modal.kind == "trust" })
		if z.modal.challenge.check.Fingerprint != s.Fingerprint || z.modal.testID == "" {
			t.Fatal("wrong host challenge")
		}
	}
	finish := func(secret string, failed bool) {
		z.wait("test result", func() bool { return z.modal == editor && z.remote.Count() == 0 })
		z.render()
		if z.badNotice != failed || len(z.tabs) != 0 || len(z.book.List()) != 0 || s.SFTPOpens.Load() != 0 || len(s.Sizes) > 0 ||
			z.value("group") != "待验证" || z.value("secret") != secret || z.value("name") != "未保存的连接" {
			t.Fatal("test had side effects, changed the form, or returned unexpected result", z.notice)
		}
	}
	start()
	z.click("apply", false)
	finish("incorrect", true)
	z.set("secret", s.Password)
	start()
	z.click("apply", false)
	finish(s.Password, false)
	if !strings.Contains(z.notice, "测试成功") {
		t.Fatal(z.notice)
	}
	z.set("secret", "")
	z.snap("test-connection")
	z.set("secret", s.Password)
	start()
	z.click("cancel", false)
	z.wait("test close", func() bool { return z.remote.Count() == 0 && z.modal == editor })
	if z.modal != editor || z.value("secret") != s.Password {
		t.Fatal("cancel lost editor")
	}
	s.Interactive.Store(true)
	editor.auth = "interactive"
	z.set("secret", "")
	start()
	z.click("apply", false)
	for _, answer := range []string{s.Password, "008144"} {
		z.wait("test MFA", func() bool { return z.modal.kind == "question" })
		z.render()
		if z.value("test-response") != "" {
			t.Fatal("prior challenge answer retained")
		}
		z.set("test-response", answer)
		z.click("apply", false)
	}
	finish("", false)
	if z.value("test-response") != "" {
		t.Fatal("MFA secret retained")
	}
}
