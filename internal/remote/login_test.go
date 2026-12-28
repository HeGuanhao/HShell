package remote

import (
	"testing"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/testssh"
)

func TestLoginWithoutSaving(t *testing.T) {
	f := setup(t, false)
	p, err := f.m.book.Save(profiles.Draft{Profile: f.p, Remember: true, Secret: f.server.Password})
	if err != nil {
		t.Fatal(err)
	}
	in := profiles.Draft{Profile: p, Remember: true}
	in.Profile.Host = "192.0.2.1"
	if _, _, err := f.m.book.ResolveDraft(in); err == nil {
		t.Fatal("saved credential rebound to edited host")
	}
	in.Profile = p
	in.Profile.User = "other"
	if _, _, err := f.m.book.ResolveDraft(in); err == nil {
		t.Fatal("saved credential reused on a different login")
	}
	in.Profile = p
	in.Profile.Name = "draft only"
	for _, accept := range []bool{false, true} {
		if err = f.m.TestLogin("test", in); err != nil {
			t.Fatal(err)
		}
		check := f.wait("host").Data.(HostCheck)
		if check.Fingerprint != f.server.Fingerprint {
			t.Fatal("wrong fingerprint")
		}
		if err = f.m.Answer("test", accept); err != nil {
			t.Fatal(err)
		}
		e := f.wait("tested")
		if (e.Code == "") != accept || f.m.Count() != 0 || f.m.book.Fingerprint(p.Address()) != "" ||
			f.m.book.List()[0] != p || len(f.server.Sizes) != 0 || f.server.SFTPOpens.Load() != 0 {
			t.Fatal("probe persisted state or opened a shell", e)
		}
	}
}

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
	checkRoute := func(id string) {
		t.Helper()
		for _, server := range []*testssh.Server{hop, f.server} {
			check := f.wait("host").Data.(HostCheck)
			if check.Fingerprint != server.Fingerprint {
				t.Fatal("wrong hop", check)
			}
			if err = f.m.Answer(id, true); err != nil {
				t.Fatal(err)
			}
		}
		for _, v := range []string{f.server.Password, "008144"} {
			q := f.wait("question").Data.(Question)
			if q.Address != p.Address() || q.Prompt == "" {
				t.Fatal(q)
			}
			if f.m.Respond(id, "obsolete", v, true) == nil {
				t.Fatal("stale answer accepted")
			}
			if err = f.m.Respond(id, q.Token, v, true); err != nil {
				t.Fatal(err)
			}
			if f.m.Respond(id, q.Token, v, true) == nil {
				t.Fatal("duplicate answer accepted")
			}
		}
	}
	if err = f.m.TestLogin("probe", profiles.Draft{Profile: p}); err != nil {
		t.Fatal(err)
	}
	checkRoute("probe")
	if result := f.wait("tested"); result.Code != "" || f.m.Count() != 0 || len(f.server.Sizes) != 0 || f.server.SFTPOpens.Load() != 0 ||
		f.m.book.Fingerprint(jump.Address()) != "" || f.m.book.Fingerprint(p.Address()) != "" {
		t.Fatal("login test opened a shell or persisted a hop", result)
	}
	// A real login still requires explicit trust at both hops.
	if err = f.m.Open("via", p.ID, "", 80, 22); err != nil {
		t.Fatal(err)
	}
	checkRoute("via")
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
