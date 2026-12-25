package remote

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestForwardBoundToSession(t *testing.T) {
	f := setup(t, false)
	f.open("a", f.server.Password, true)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	f.server.TunnelPort.Store(int32(port))
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	for _, action := range []string{"stop", "disconnect"} {
		rule, err := f.m.ForwardLocal("a", 0, "127.0.0.1", port)
		if err != nil || len(f.m.Forwards("a")) != 1 {
			t.Fatal(rule, err)
		}
		addr, _, _ := net.SplitHostPort(rule.Local)
		if addr != "127.0.0.1" {
			t.Fatal("non-loopback listener")
		}
		c, err := net.DialTimeout("tcp", rule.Local, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(3 * time.Second))
		c.Write([]byte("abcdef"))
		var b [6]byte
		if _, err = io.ReadFull(c, b[:]); err != nil || string(b[:]) != "abcdef" {
			t.Fatal(err)
		}
		if action == "stop" {
			f.m.StopForward("a", rule.Local)
		} else {
			f.m.Stop("a")
			f.wait("closed")
		}
		if _, err = c.Read(b[:]); err == nil {
			t.Fatal("relay survived cancellation")
		}
		c.Close()
		listener, err := net.Listen("tcp4", rule.Local)
		if err != nil {
			t.Fatal("listener leaked", err)
		}
		listener.Close()
	}
}
