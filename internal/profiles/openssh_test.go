package profiles

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenSSHSafeImportExport(t *testing.T) {
	config := "Host bastion\n HostName gateway.example\n User demo\n IdentityFile secret.key\nHost web\n HostName 192.0.2.10\n ProxyJump bastion\nLocalCommand ignored\nForwardAgent yes\nHost *\n Port=2222\n User person\n"
	plan, err := ParseOpenSSH(strings.NewReader(config), "default")
	if err != nil || len(plan.Profiles) != 2 || plan.Profiles[1].JumpID != plan.Profiles[0].ID || plan.Profiles[0].Port != 2222 {
		t.Fatal(err, plan)
	}
	s, err := Load(filepath.Join(t.TempDir(), "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Import(plan); err != nil {
		t.Fatal(err)
	}
	if groups := s.Groups(); len(groups) != 1 || groups[0] != "OpenSSH" {
		t.Fatal("missing imported group", groups)
	}
	var data disk
	if legacy, err := ReadConfig(s.path, &data); err != nil || legacy || data.Version != 2 {
		t.Fatal("jump route not downgrade protected", err)
	}
	s, err = Load(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Import(plan) == nil || len(s.List()) != 2 {
		t.Fatal("duplicate import")
	}
	p := plan.Profiles[0]
	p.JumpID = plan.Profiles[1].ID
	if _, err = s.Save(Draft{Profile: p}); err == nil {
		t.Fatal("cycle accepted")
	}
	p.JumpID = ""
	if _, err = s.Save(Draft{Profile: p, Remember: true, Secret: "not-exported"}); err != nil {
		t.Fatal(err)
	}
	out, err := ExportOpenSSH(s.List())
	if err != nil || !strings.Contains(out, "ProxyJump bastion") {
		t.Fatal(err, out)
	}
	for _, bad := range []string{"ignored", "IdentityFile", "secret.key", "not-exported", "ForwardAgent yes"} {
		if strings.Contains(out, bad) {
			t.Fatal(bad)
		}
	}
	round, err := ParseOpenSSH(strings.NewReader(out), "default")
	if err != nil || len(round.Profiles) != 2 {
		t.Fatal(err)
	}
	for _, bad := range []string{"Host *\nUser abc", "Host a\nProxyCommand x", "Host a\nProxyJump missing", "Host a\nHostName %x", "Host a\nInclude extra", "Host a\nHost a*\n ProxyJump link", "Host a\n Match exec true\n ProxyCommand false", "Host a\n ProxyJump b\n Host b\n ProxyJump a"} {
		if _, err := ParseOpenSSH(strings.NewReader(bad), "default"); err == nil {
			t.Fatal("unsafe import", bad)
		}
	}
}
