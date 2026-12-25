package remote

import (
	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/testssh"
	"testing"
)

func TestJumpAndInteractiveAuthentication(t *testing.T) {
	f := setup(t, false)
	hop, err := testssh.Start(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hop.Close()
	hop.TunnelPort.Store(int32(f.server.Port))
	jump := f.p
	jump.ID = ""
	jump.Name = "bastion"
	jump.Port = hop.Port
	jump, err = f.m.book.Save(profiles.Draft{Profile: jump, Secret: hop.Password, Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	f.server.Interactive.Store(true)
	p := f.p
	p.Auth = "interactive"
	p.JumpID = jump.ID
	p, err = f.m.book.Save(profiles.Draft{Profile: p, Secret: "do not store", Remember: true})
	if err != nil || p.Remembered {
		t.Fatal(p, err)
	}
	if err = f.m.Open("via", p.ID, "", 80, 22); err != nil {
		t.Fatal(err)
	}
	for _, server := range []*testssh.Server{hop, f.server} {
		check := f.wait("host").Data.(HostCheck)
		if check.Fingerprint != server.Fingerprint {
			t.Fatal("wrong hop", check)
		}
		if err = f.m.Answer("via", true); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []string{f.server.Password, "008144"} {
		q := f.wait("question").Data.(Question)
		if q.Address != p.Address() || q.Prompt == "" {
			t.Fatal(q)
		}
		if f.m.Respond("via", "obsolete", v, true) == nil {
			t.Fatal("stale answer accepted")
		}
		if err = f.m.Respond("via", q.Token, v, true); err != nil {
			t.Fatal(err)
		}
		if f.m.Respond("via", q.Token, v, true) == nil {
			t.Fatal("duplicate answer accepted")
		}
	}
	f.wait("ready")
	if f.m.get("via").fingerprint != f.server.Fingerprint {
		t.Fatal("checkpoint pinned jump instead of target")
	}
	if err = f.m.Input("via", "hello-via-hop"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("hello-via-hop")
	if _, err = f.m.List("via", "/tmp"); err != nil {
		t.Fatal(err)
	}
	if f.m.book.Delete(jump.ID) == nil {
		t.Fatal("allowed broken route")
	}
	f.m.Stop("via")
	f.wait("closed")
	if err = f.m.Open("reject", p.ID, "", 80, 24); err != nil {
		t.Fatal(err)
	}
	q := f.wait("question").Data.(Question)
	if err = f.m.Respond("reject", q.Token, "", false); err != nil {
		t.Fatal(err)
	}
	f.wait("closed")
}
