package remote

import (
	"context"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/HeGuanhao/HShell/internal/diag"
)

type Forward struct{ Local, Target string }
type forwarding struct {
	mu        sync.Mutex
	listeners map[string]*tunnel
	traffic   chan struct{}
}
type tunnel struct {
	Forward
	l      net.Listener
	ctx    context.Context
	cancel context.CancelFunc
}

func (m *Manager) ForwardLocal(id string, local int, host string, port int) (Forward, error) {
	s, err := m.ready(id)
	if err != nil {
		return Forward{}, err
	}
	host = strings.TrimSpace(host)
	if local < 0 || local > 65535 || port <= 0 || port > 65535 || host == "" || len(host) > 255 ||
		strings.ContainsAny(host, "/@[]\\") || strings.IndexFunc(host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 ||
		strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return Forward{}, diag.New(diag.Forward, "请填写有效目标地址和端口，IPv6 地址不加方括号")
	}
	f := &s.forward
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.listeners) >= 8 {
		return Forward{}, diag.New(diag.Forward, "每个会话最多可同时转发 8 个端口")
	}
	if s.ctx.Err() != nil {
		return Forward{}, errClosed
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
	if err != nil {
		return Forward{}, err
	}
	if f.listeners == nil {
		f.listeners = make(map[string]*tunnel)
		f.traffic = make(chan struct{}, 16)
	}
	ctx, cancel := context.WithCancel(s.ctx)
	t := &tunnel{Forward: Forward{l.Addr().String(), net.JoinHostPort(host, strconv.Itoa(port))}, l: l, ctx: ctx, cancel: cancel}
	f.listeners[t.Local] = t
	go s.listen(t)
	return t.Forward, nil
}

func (m *Manager) Forwards(id string) []Forward {
	s := m.get(id)
	if s == nil {
		return nil
	}
	f := &s.forward
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Forward, 0, len(f.listeners))
	for _, v := range f.listeners {
		out = append(out, v.Forward)
	}
	slices.SortFunc(out, func(a, b Forward) int { return strings.Compare(a.Local, b.Local) })
	return out
}

func (m *Manager) StopForward(id, local string) {
	s := m.get(id)
	if s == nil {
		return
	}
	f := &s.forward
	f.mu.Lock()
	t := f.listeners[local]
	delete(f.listeners, local)
	f.mu.Unlock()
	if t != nil {
		t.cancel()
		t.l.Close()
	}
}

// The UI can immediately reopen a workspace after receiving "closed".
// Close synchronously before that event, even if the accept goroutine has
// not yet started. A concurrent new listener observes the cancelled context.
func (f *forwarding) closeListeners() {
	f.mu.Lock()
	listeners := f.listeners
	f.listeners = nil
	f.mu.Unlock()
	for _, t := range listeners {
		t.cancel()
		t.l.Close()
	}
}

func (s *session) listen(t *tunnel) {
	f := &s.forward
	stop := context.AfterFunc(t.ctx, func() { t.l.Close() })
	defer func() {
		stop()
		t.cancel()
		t.l.Close()
		f.mu.Lock()
		if f.listeners[t.Local] == t {
			delete(f.listeners, t.Local)
		}
		f.mu.Unlock()
	}()
	for {
		local, err := t.l.Accept()
		if err != nil {
			return
		}
		select {
		case f.traffic <- struct{}{}:
			go s.relay(t, local)
		default:
			local.Close()
		}
	}
}

func (s *session) relay(t *tunnel, local net.Conn) {
	defer func() { <-s.forward.traffic }()
	defer local.Close()
	stop := context.AfterFunc(t.ctx, func() { local.Close() })
	defer stop()
	// Bound stalled channel opens with the session traffic slots. Never set
	// a socket-wide deadline on the existing interactive SSH connection.
	timer := time.AfterFunc(15*time.Second, func() { local.Close() })
	dest, err := s.client.Dial("tcp", t.Target)
	timely := timer.Stop()
	if err != nil {
		return
	}
	defer dest.Close()
	if !timely || t.ctx.Err() != nil {
		return
	}
	abort := context.AfterFunc(t.ctx, func() { dest.Close() })
	defer abort()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := io.Copy(dest, local)
		if writer, ok := dest.(interface{ CloseWrite() error }); ok && err == nil {
			writer.CloseWrite()
		} else {
			dest.Close()
		}
	}()
	io.Copy(local, dest)
	local.Close()
	dest.Close()
	<-done
}
