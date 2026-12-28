package main

import (
	"crypto/rand"
	"strconv"
	"strings"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
)

func (a *desktop) connectionDraft(d *popup) profiles.Draft {
	p := d.source
	p.Name, p.Host, p.User = a.value("name"), a.value("host"), a.value("user")
	p.Port, _ = strconv.Atoi(strings.TrimSpace(a.value("port")))
	p.KeyPath, p.StartDir, p.Group = a.value("key"), a.value("dir"), a.value("group")
	p.Auth, p.Encoding = d.auth, d.encoding
	return profiles.Draft{Profile: p, Remember: d.remember, Secret: a.value("secret")}
}

func (a *desktop) testConnection() {
	d := a.modal
	if d == nil || d.kind != "edit" || d.busy || a.closing {
		return
	}
	draft := a.connectionDraft(d)
	id := rand.Text()
	if err := a.remote.TestLogin(id, draft); err != nil {
		a.warn(err)
		return
	}
	// Keep the editor's Win32 fields hidden and intact until the test ends.
	// MFA answers use a separate masked EDIT and never replace the password.
	a.modal = &popup{parent: d, testID: id, source: draft.Profile}
	a.testProgress()
}

func (a *desktop) testProgress() {
	d := a.modal
	d.kind, d.title, d.icon = "testing", "测试连接", "PlugZap"
	d.verified, d.challenge, d.question = false, challenge{}, authQuestion{}
	a.set("test-response", "")
	a.notice, a.down, a.hot, a.focusNext = "", "", "", "terminal"
	a.invalidate()
}

func (a *desktop) finishTest() {
	d := a.modal
	a.set("test-response", "")
	a.modal = d.parent
	a.down, a.hot, a.focusNext = "", "", "host"
	a.invalidate()
}

func (a *desktop) testEvent(e remote.Event) {
	d := a.modal
	switch e.Kind {
	case "host":
		d.challenge = challenge{e.ID, e.Data.(remote.HostCheck)}
		d.kind, d.title, d.icon = "trust", "测试连接 · 核对主机指纹", "ShieldCheck"
		if d.challenge.check.Previous != "" {
			d.title, d.icon = "测试连接 · 指纹已变化", "TriangleAlert"
		}
	case "question":
		d.question = authQuestion{e.ID, e.Data.(remote.Question)}
		d.kind, d.title, d.icon, a.focusNext = "question", "测试连接 · 交互式认证", "KeyRound", "test-response"
	case "tested":
		a.finishTest()
		if e.Code != "" {
			a.problem(e.Code, "测试失败 · "+e.Data.(string))
		} else {
			a.toast(e.Data.(string), false)
		}
	}
	a.invalidate()
}
