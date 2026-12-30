// Package testssh provides a loopback SSH fixture for integration tests.
// It never invokes a local shell and its SFTP filesystem lives only in RAM.
package testssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/text/encoding/simplifiedchinese"
)

type Server struct {
	Listener         net.Listener
	Password         string
	Port             int
	Fingerprint      string
	Sizes            chan [2]int
	Inputs           chan string
	GB               atomic.Bool
	Interactive      atomic.Bool
	TunnelPort       atomic.Int32
	DisableSFTP      atomic.Bool
	MaxSessions      atomic.Int32
	RefuseNext       atomic.Bool
	TreeMode         atomic.Int32
	TreeRequests     atomic.Int32
	TreeCommits      atomic.Int32
	SFTPOpens        atomic.Int64
	StallSFTP        atomic.Bool
	WriteLimit       atomic.Int64
	DenyWrite        atomic.Bool
	FileReadBytes    atomic.Int64
	FileWriteBytes   atomic.Int64
	DropWriteAt      atomic.Int64
	DropAfterRename  atomic.Bool
	Renames          atomic.Int64
	StallReadDir     atomic.Bool
	ReadingDir       atomic.Int32
	DirectoryRows    atomic.Int32
	DirectoryBatches atomic.Int32
	DiskSequence     atomic.Uint64
	config           *ssh.ServerConfig
	fs               sftp.Handlers
	samples          atomic.Int64
	mu               sync.Mutex
	conns            map[net.Conn]bool
	closed           bool
}

func Start(allowed ssh.PublicKey) (*Server, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{Listener: listener, Password: rand.Text(), Port: listener.Addr().(*net.TCPAddr).Port,
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()), Sizes: make(chan [2]int, 64), Inputs: make(chan string, 16),
		conns: map[net.Conn]bool{}}
	s.fs = memoryFS(s)
	s.config = &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if c.User() == "demo" && subtle.ConstantTimeCompare(p, []byte(s.Password)) == 1 {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	s.config.KeyboardInteractiveCallback = func(c ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		if !s.Interactive.Load() || c.User() != "demo" {
			return nil, errors.New("interactive disabled")
		}
		answer, err := challenge("demo", "HShell test", []string{"Password:", "Verification code:"}, []bool{false, false})
		if err != nil || len(answer) != 2 || answer[0] != s.Password || answer[1] != "008144" {
			return nil, errors.New("interactive rejected")
		}
		return nil, nil
	}
	if allowed != nil {
		s.config.PublicKeyCallback = func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), allowed.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("denied")
		}
	}
	s.config.AddHostKey(signer)
	for _, dir := range []string{"/home", "/home/demo", "/home/demo/文档", "/etc", "/var", "/var/log", "/opt", "/opt/services", "/tmp"} {
		if err = s.fs.FileCmd.Filecmd(sftp.NewRequest("Mkdir", dir)); err != nil {
			listener.Close()
			return nil, err
		}
	}
	for _, name := range []string{"readme.txt", ".profile", "report.csv", "配置示例.yaml"} {
		r := sftp.NewRequest("Put", "/home/demo/"+name)
		r.Flags = 2 | 8
		f, e := s.fs.FilePut.Filewrite(r)
		if e != nil {
			listener.Close()
			return nil, e
		}
		_, _ = f.WriteAt([]byte("HShell 测试文件\r\n"), 0)
	}
	go s.accept()
	return s, nil
}

func (s *Server) accept() {
	for {
		c, err := s.Listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			c.Close()
			return
		}
		s.conns[c] = true
		s.mu.Unlock()
		go s.serve(c)
	}
}

// Samples counts SSH monitor requests accepted by the test fixture.
func (s *Server) Samples() int64 { return s.samples.Load() }

func (s *Server) Drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		c.Close()
	}
}

func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.Listener.Close()
	s.Drop()
}

func (s *Server) serve(conn net.Conn) {
	defer func() { conn.Close(); s.mu.Lock(); delete(s.conns, conn); s.mu.Unlock() }()
	cfg := *s.config
	if !s.Interactive.Load() {
		cfg.KeyboardInteractiveCallback = nil
	}
	c, in, reqs, err := ssh.NewServerConn(conn, &cfg)
	if err != nil {
		return
	}
	defer c.Close()
	go ssh.DiscardRequests(reqs)
	var sessions atomic.Int32
	for next := range in {
		if next.ChannelType() == "direct-tcpip" {
			go s.loopbackTunnel(next)
			continue
		}
		if next.ChannelType() != "session" {
			next.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		if limit := s.MaxSessions.Load(); s.RefuseNext.Swap(false) || (limit > 0 && sessions.Load() >= limit) {
			next.Reject(ssh.ResourceShortage, "session limit")
			continue
		}
		ch, requests, e := next.Accept()
		if e != nil {
			return
		}
		sessions.Add(1)
		go func() {
			defer sessions.Add(-1)
			s.handle(ch, requests)
		}()
	}
}

// Only the loopback port explicitly selected by the current test is reachable.
func (s *Server) loopbackTunnel(next ssh.NewChannel) {
	var dest struct {
		Host       string
		Port       uint32
		Source     string
		SourcePort uint32
	}
	if ssh.Unmarshal(next.ExtraData(), &dest) != nil || dest.Host != "127.0.0.1" || dest.Port == 0 || dest.Port != uint32(s.TunnelPort.Load()) {
		next.Reject(ssh.Prohibited, "loopback test destination required")
		return
	}
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort(dest.Host, strconv.Itoa(int(dest.Port))), 2*time.Second)
	if err != nil {
		next.Reject(ssh.ConnectionFailed, "unavailable")
		return
	}
	defer conn.Close()
	ch, reqs, err := next.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	go ssh.DiscardRequests(reqs)
	go func() { io.Copy(conn, ch); conn.Close() }()
	io.Copy(ch, conn)
}

func (s *Server) handle(ch ssh.Channel, requests <-chan *ssh.Request) {
	for r := range requests {
		switch r.Type {
		case "pty-req":
			var p struct {
				Term             string
				Cols, Rows, W, H uint32
				Modes            string
			}
			err := ssh.Unmarshal(r.Payload, &p)
			if err == nil {
				select {
				case s.Sizes <- [2]int{int(p.Cols), int(p.Rows)}:
				default:
				}
			}
			r.Reply(err == nil && p.Term == "xterm-256color", nil)
		case "window-change":
			var d struct{ Cols, Rows, W, H uint32 }
			if ssh.Unmarshal(r.Payload, &d) == nil {
				select {
				case s.Sizes <- [2]int{int(d.Cols), int(d.Rows)}:
				default:
				}
			}
		case "shell":
			r.Reply(true, nil)
			go s.echo(ch)
		case "exec":
			var args struct{ Cmd string }
			if ssh.Unmarshal(r.Payload, &args) != nil {
				r.Reply(false, nil)
				continue
			}
			if mode := s.TreeMode.Load(); mode != 0 && strings.HasPrefix(args.Cmd, "python3 -I -S -c ") && strings.Contains(args.Cmd, "def sweep(") {
				r.Reply(true, nil)
				s.treeFixture(ch, mode, args.Cmd)
				return
			}
			if !strings.Contains(args.Cmd, "@hs:cpu") {
				r.Reply(false, nil)
				continue
			}
			r.Reply(true, nil)
			n := s.samples.Add(1)
			sample := Sample(n)
			if seq := s.DiskSequence.Load(); seq != 0 {
				sample = strings.Replace(sample, "vda:1 ", fmt.Sprintf("vda:%d ", seq), 1)
			}
			fmt.Fprint(ch, sample)
			ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{0}))
			ch.Close()
			return
		case "subsystem":
			var args struct{ Name string }
			ok := ssh.Unmarshal(r.Payload, &args) == nil && args.Name == "sftp" && !s.DisableSFTP.Load()
			r.Reply(ok, nil)
			if !ok {
				continue
			}
			s.SFTPOpens.Add(1)
			if s.StallSFTP.Load() {
				_, _ = io.Copy(io.Discard, ch)
				return
			}
			srv := sftp.NewRequestServer(ch, s.fs, sftp.WithStartDirectory("/home/demo"))
			_ = srv.Serve()
			_ = srv.Close()
			return
		default:
			r.Reply(false, nil)
		}
	}
}

func (s *Server) echo(ch ssh.Channel) {
	defer ch.Close()
	greeting := "\x1b[1;36mHShell\x1b[0m · 本机集成测试\r\n终端已就绪，中文显示正常。\r\n\x1b[32mdemo@localhost\x1b[0m:\x1b[34m~\x1b[0m$ "
	if s.GB.Load() {
		greeting, _ = simplifiedchinese.GB18030.NewEncoder().String(greeting)
	}
	// Intentionally split a Chinese character at the SSH packet boundary.
	i := strings.Index(greeting, " · ") + 5
	if i < 5 {
		i = 25
	}
	_, _ = io.WriteString(ch, greeting[:i])
	time.Sleep(22 * time.Millisecond)
	_, _ = io.WriteString(ch, greeting[i:])
	buf := make([]byte, 32768)
	for {
		n, err := ch.Read(buf)
		if err != nil {
			return
		}
		text := string(buf[:n])
		if len(text) <= 256 {
			select {
			case s.Inputs <- text:
			default:
			}
		}
		if text == "\x04" {
			ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{0}))
			return
		}
		if text == "\x1b[99~" {
			for i := range 4096 {
				if _, e := io.WriteString(ch, strconv.Itoa(i)+"-"+strings.Repeat("终端", 24)+"\r\n"); e != nil {
					return
				}
			}
			continue
		}
		if _, err = ch.Write(buf[:n]); err != nil {
			return
		}
	}
}

func Sample(n int64) string {
	return fmt.Sprintf(`@hs:os
Linux 6.8.0-test
@hs:cpu
cpu  %d 0 %d %d 0 0 0 0 0 0
@hs:mem
MemTotal: 8388608 kB
MemAvailable: 5324800 kB
SwapTotal: 2097152 kB
SwapFree: 2031616 kB
@hs:up
892019.70 173235.0
@hs:load
0.42 0.58 0.36 2/300 129
@hs:net
 lo: 912 2 0 0 0 0 0 0 912 1 0 0 0 0 0 0
 eth0: %d 2 0 0 0 0 0 0 %d 2 0 0 0 0 0 0
@hs:io
vda:1 %d %d %d %d %d %d %d %d
@hs:disk
/dev/sda1 104857600 42000000 62857600 41%% /
/dev/sdb 209715200 99215200 110500000 47%% /data
@hs:ps
12.3 6.4 580 worker
3.8 2.1 782 sshd
1.1 0.2 731 top
@hs:processes
3
@hs:end
`, 100+n*20, 250+n*5, 1900+n*75, n*1048576, n*262144, n*20, n*4096, n*10, n*1024, n*45, n*16, n*80, n*96)
}
