package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/HeGuanhao/HShell/internal/update"
	"github.com/lxn/win"
)

func TestErrorGuideText(t *testing.T) {
	for _, query := range []string{"HS1001", "hs3008", "1618", "主机指纹"} {
		text, n := guideResults(query)
		if n == 0 || !strings.Contains(text, strings.ToUpper(query)) {
			t.Fatal("search failed", query)
		}
	}
	if text, n := guideResults("nothing invalid"); n != 0 || !strings.Contains(text, "未找到") {
		t.Fatal("empty query result")
	}
	if text := startupProblem(diag.New(diag.Decrypt, "原件保留")); !strings.Contains(text, "HS2005") || !strings.Contains(text, "Windows") || !strings.Contains(text, "原件保留") {
		t.Fatal(text)
	}
	if text := updateMessage(fmt.Errorf("private data: %w", update.ErrIntegrity)); strings.Contains(text, "private") || !strings.Contains(text, "HS6002") {
		t.Fatal("unexpected update message", text)
	}
}

func TestErrorGuideWindow(t *testing.T) {
	z := newStudio(t)
	z.warn(diag.New(diag.Fingerprint, "fixture.private.invalid"))
	if !strings.HasPrefix(z.notice, "HS3008") || z.lastCode != diag.Fingerprint {
		t.Fatal("notice missing code")
	}
	z.click("error-notice", false)
	if z.modal == nil || z.modal.kind != "errors" || z.value("lookup") != "HS3008" || !strings.Contains(z.value("notices"), "主机指纹") || strings.Contains(z.value("notices"), "fixture.private.invalid") {
		t.Fatal("error details or pending search mismatch")
	}
	z.snap("error-guide")
	z.click("all-errors", false)
	if z.value("lookup") != "" || !strings.Contains(z.value("notices"), "HS9999") || !strings.Contains(z.value("notices"), "1618") {
		t.Fatal("show all failed")
	}
	for _, dpi := range []int{96, 120, 144, 192} {
		z.dimensions(960, 590, dpi)
		z.set("lookup", "1618")
		z.render()
		if z.modal.top != 1 || !strings.Contains(z.value("notices"), "另一项安装") {
			t.Fatal("MSI lookup failed")
		}
		z.set("lookup", "连接")
		z.render()
		if z.modal.top < 2 {
			t.Fatal("keyword filter")
		}
		z.click("recent-error", false)
		if z.value("lookup") != "HS3008" || z.modal.top != 1 {
			t.Fatal("last error lookup")
		}
	}
	z.click("close-errors", false)
	if z.modal != nil {
		t.Fatal("close failed")
	}
	z.warn(errors.New("unknown"))
	z.command(cmdErrorGuide)
	z.render()
	if z.modal == nil || z.value("lookup") != "HS9999" {
		t.Fatal("menu lookup")
	}
	z.press(win.VK_ESCAPE, z.fieldsHandle("lookup"), 0)
	if z.modal != nil {
		t.Fatal("escape failed")
	}
	z.transfer("fixture", remote.Transfer{State: "failed", Name: "test", ID: "1", Message: "failed", Code: diag.Checksum})
	if !strings.HasPrefix(z.notice, "HS4012") || !strings.HasPrefix(z.transfers[0].Message, "HS4012") {
		t.Fatal("transfer code")
	}
}
