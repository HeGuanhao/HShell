// Package remote manages SSH lifetimes. A new connection attempt always gets
// a fresh ID, so delayed events cannot mutate a tab after a reconnect.
package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"golang.org/x/crypto/ssh"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

type Event struct {
	Code       diag.Code `json:"code,omitempty"`
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Data       any       `json:"data"`
	Unexpected bool      `json:"unexpected,omitempty"`
}

type HostCheck struct {
	Address     string `json:"address"`
	Algorithm   string `json:"algorithm"`
	Previous    string `json:"previous"`
	Fingerprint string `json:"fingerprint"`
}

type Manager struct {
	idleTimeout time.Duration
	mu          sync.RWMutex
	sessions    map[string]*session
	closing     bool
	wg          sync.WaitGroup
	book        *profiles.Store
	emit        func(Event)
	slots       chan struct{}
	handshakes  chan struct{}
	queue       transferPool
	records     sync.Mutex
	creating    map[string]bool     // filenames reserved before the first atomic save
	recovered   map[string]Transfer // protected by records; always revalidate on resume
}

type session struct {
	idle        idleClock
	id          string
	profile     profiles.Profile
	testOnly    bool
	fingerprint string
	owner       *Manager
	ctx         context.Context
	cancel      context.CancelCauseFunc
	active      atomic.Bool
	fileSlots   chan struct{}
	answer      chan bool
	pending     atomic.Bool
	questionMu  sync.Mutex
	token       string
	reply       chan answer
	client      *ssh.Client
	shell       *ssh.Session
	stdin       io.WriteCloser
	inputMu     sync.Mutex
	outputMu    sync.Mutex
	chunks      chan []byte
	drained     chan struct{}
	outstanding chan struct{}
	monitoring  atomic.Bool
	previous    *rawSample
	streamSlots chan struct{}
	transfers   transferChannels
	cleanups    transferChannels
	forward     forwarding
}

var (
	errClosed = diag.New(diag.Disconnected, "会话已断开")
	errStop   = errors.New("已手动断开")
	errSecret = diag.New(diag.Secret, "需要私钥口令，请输入后重试")
)

func New(book *profiles.Store, emit func(Event)) *Manager {
	return &Manager{book: book, emit: emit, sessions: make(map[string]*session), slots: make(chan struct{}, MaxParallelTransfers), queue: transferPool{limit: DefaultParallelTransfers}, handshakes: make(chan struct{}, 5)}
}

func (m *Manager) Open(id, profileID, secret string, cols, rows int) error {
	p, secret, err := m.book.Resolve(profileID, secret)
	if err != nil {
		return err
	}
	return m.start(id, p, secret, cols, rows, false)
}

// TestLogin follows the same bounded login path as Open, including jump
// hosts and interactive questions. It never requests a PTY or remote shell.
func (m *Manager) TestLogin(id string, draft profiles.Draft) error {
	p, secret, err := m.book.ResolveDraft(draft)
	if err != nil {
		return err
	}
	return m.start(id, p, secret, 0, 0, true)
}

func (m *Manager) start(id string, p profiles.Profile, secret string, cols, rows int, testOnly bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return errClosed
	}
	if _, exists := m.sessions[id]; id == "" || len(id) > 128 || exists {
		return diag.New(diag.SSH, "会话标识无效或已使用")
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	s := &session{id: id, profile: p, owner: m, ctx: ctx, cancel: cancel, testOnly: testOnly, answer: make(chan bool, 1),
		streamSlots: make(chan struct{}, 12), fileSlots: make(chan struct{}, 6), chunks: make(chan []byte, 4), drained: make(chan struct{}), outstanding: make(chan struct{}, 2)}
	m.sessions[id] = s
	m.wg.Add(1)
	go s.run(secret, cols, rows)
	return nil
}

func (m *Manager) get(id string) *session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sessions[id]
}

func (m *Manager) ready(id string) (*session, error) {
	s := m.get(id)
	if s == nil || !s.active.Load() || s.ctx.Err() != nil {
		return nil, errClosed
	}
	return s, nil
}

func (m *Manager) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.sessions)
}

func (m *Manager) Stop(id string) {
	if s := m.get(id); s != nil {
		s.cancel(errStop)
	}
}

// AbortInput closes the failed input path without reporting a manual stop.
// A network write can fail before shell.Wait observes the same disconnect.
func (m *Manager) AbortInput(id string) {
	if s := m.get(id); s != nil {
		s.cancel(diag.New(diag.Terminal, "SSH 输入已中断，请重新连接"))
	}
}

func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closing = true
	for _, s := range m.sessions {
		s.cancel(errStop)
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	if m.book != nil {
		_ = m.book.FlushRecent()
	}
}

func (s *session) send(kind string, data any) {
	s.owner.emit(Event{ID: s.id, Kind: kind, Data: data})
}

func (s *session) run(secret string, cols, rows int) {
	var err error
	defer s.owner.wg.Done()
	defer func() {
		if recover() != nil {
			err = diag.New(diag.SSH, "此会话发生内部错误，请重新连接")
		}
		wasOnline := s.active.Swap(false)
		s.setIdle(0)
		if cause := context.Cause(s.ctx); cause != nil {
			err = cause
		}
		s.cancel(err)
		s.forward.closeListeners()
		s.owner.mu.Lock()
		delete(s.owner.sessions, s.id)
		shuttingDown := s.owner.closing
		s.owner.mu.Unlock()
		if shuttingDown {
			return
		}
		if s.testOnly {
			result := Event{ID: s.id, Kind: "tested", Data: "测试成功 · SSH 身份验证通过，已断开测试连接"}
			if err != nil {
				code, msg := connectionProblem(err)
				if errors.Is(err, errSecret) {
					code, msg = diag.Secret, "请输入私钥口令后再测试"
				}
				result.Code, result.Data = code, msg
			}
			s.owner.emit(result)
			return
		}
		if errors.Is(err, errSecret) {
			s.owner.emit(Event{ID: s.id, Kind: "passphrase", Data: err.Error(), Code: diag.Secret})
			return
		}
		if err == nil {
			s.send("closed", "远程会话已结束")
		} else {
			var exit *ssh.ExitError
			// Distinguish transport loss from user disconnect and shell exit.
			code, message := connectionProblem(err)
			lost := wasOnline && code != diag.Idle && !errors.Is(err, errStop) && !errors.As(err, &exit)
			s.owner.emit(Event{ID: s.id, Kind: "closed", Data: message, Code: code, Unexpected: lost})
		}
	}()
	err = s.connect(secret, cols, rows)
}

func friendly(err error) string {
	_, text := connectionProblem(err)
	return text
}

func connectionProblem(err error) (diag.Code, string) {
	msg := err.Error()
	code := diag.Of(err, diag.SSH)
	var missing *ssh.ExitMissingError
	var exit *ssh.ExitError
	switch {
	case errors.Is(err, errStop):
		return "", msg
	case errors.As(err, &exit):
		return "", fmt.Sprintf("远程会话已结束，退出码 %d", exit.ExitStatus())
	case code == diag.Jump, code == diag.Fingerprint, code == diag.Challenge:
		// Preserve the specific action and the host being verified.
	case errors.As(err, &missing), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), code == diag.Disconnected, strings.Contains(msg, "connection reset by peer"), strings.Contains(msg, "forcibly closed"):
		return diag.Disconnected, "SSH 连接意外中断，请检查网络后重新连接"
	case strings.Contains(msg, "unable to authenticate"):
		return diag.Auth, "登录失败，请检查用户名、密码或私钥"
	case code == diag.Refused, strings.Contains(msg, "connection refused"), strings.Contains(msg, "actively refused"):
		return diag.Refused, "服务器拒绝连接，请检查 SSH 服务和端口"
	case code == diag.Timeout, strings.Contains(msg, "i/o timeout"):
		return diag.Timeout, "连接超时，请检查网络、服务器地址和端口"
	case code == diag.DNS, strings.Contains(msg, "no such host"), strings.Contains(msg, "No such host is known"):
		return diag.DNS, "无法解析该主机名，请检查地址或 DNS"
	case strings.Contains(msg, "no common algorithm"):
		return diag.Algorithm, "服务器和客户端没有共同支持的 SSH 算法，请检查服务端配置"
	}
	if len(msg) > 1024 {
		msg = strings.ToValidUTF8(msg[:1024], "") + "…"
	}
	return code, msg
}

func privateKey(p profiles.Profile, secret string) ([]ssh.AuthMethod, error) {
	f, err := os.Open(p.KeyPath)
	if err != nil {
		return nil, diag.Errorf(diag.Key, "无法读取私钥: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, diag.New(diag.Key, "私钥文件无效或超过 1 MiB")
	}
	key, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, err
	}
	defer clear(key)
	signer, err := ssh.ParsePrivateKey(key)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		if secret == "" {
			return nil, errSecret
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(secret))
	}
	if err != nil {
		return nil, diag.Errorf(diag.Key, "私钥格式或口令有误: %w", err)
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
}

func (s *session) checkHost(conn net.Conn, p profiles.Profile, key ssh.PublicKey) error {
	addr := p.Address()
	fp := ssh.FingerprintSHA256(key)
	old := s.owner.book.Fingerprint(addr)
	if old == fp {
		return nil
	}
	// User interaction has its own deadline, independent of network timeouts.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return err
	}
	s.pending.Store(true)
	defer s.pending.Store(false)
	s.send("host", HostCheck{addr, key.Type(), old, fp})
	select {
	case <-s.ctx.Done():
		return context.Cause(s.ctx)
	case <-time.After(2 * time.Minute):
		return diag.New(diag.Fingerprint, "等待确认主机指纹超时")
	case accepted := <-s.answer:
		if !accepted {
			return diag.New(diag.Fingerprint, "未信任主机指纹，已中止连接")
		}
		if !s.testOnly {
			if err := s.owner.book.Trust(addr, old, fp); err != nil {
				return err
			}
		}
	}
	return conn.SetDeadline(time.Now().Add(20 * time.Second))
}

func (m *Manager) Answer(id string, accept bool) error {
	s := m.get(id)
	if s == nil || !s.pending.CompareAndSwap(true, false) {
		return diag.New(diag.Fingerprint, "指纹确认已失效")
	}
	s.answer <- accept
	return nil
}

func dimension(n, limit int) int { return min(max(n, 2), limit) }
func (s *session) connect(secret string, cols, rows int) error {
	select {
	case s.owner.handshakes <- struct{}{}:
	case <-s.ctx.Done():
		return context.Cause(s.ctx)
	}
	release := sync.OnceFunc(func() { <-s.owner.handshakes })
	defer release()
	p := s.profile
	conn, closeRoute, err := s.establish(secret)
	if err != nil {
		return err
	}
	defer closeRoute()
	if s.testOnly {
		return nil
	}
	shell, err := s.client.NewSession()
	if err != nil {
		return diag.Errorf(diag.Shell, "无法建立 SSH 通道: %w", err)
	}
	s.shell = shell
	s.stdin, err = shell.StdinPipe()
	if err != nil {
		return err
	}
	// The terminal emulator accepts UTF-8 bytes. For legacy hosts, keep decoder state across
	// reads so a split GB18030 sequence still produces exactly one character.
	var stdout, stderr io.WriteCloser
	if p.Encoding == "gb18030" {
		stdout = transform.NewWriter(s, simplifiedchinese.GB18030.NewDecoder())
		stderr = transform.NewWriter(s, simplifiedchinese.GB18030.NewDecoder())
		shell.Stdout = stdout
		shell.Stderr = stderr
	} else {
		shell.Stdout = s
		shell.Stderr = s
	}
	if err = shell.RequestPty("xterm-256color", dimension(rows, 1000), dimension(cols, 2000),
		ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}); err != nil {
		return diag.Errorf(diag.Shell, "服务器无法分配伪终端: %w", err)
	}
	if err = shell.Shell(); err != nil {
		return diag.Errorf(diag.Shell, "无法启动远程 Shell: %w", err)
	}
	if err = conn.SetDeadline(time.Time{}); err != nil {
		return err
	}
	release()
	s.owner.book.RecordUse(p, func(e error) { s.send("warning", "无法更新最近连接时间: "+e.Error()) })
	s.owner.mu.RLock()
	s.active.Store(true)
	s.setIdle(s.owner.idleTimeout)
	s.owner.mu.RUnlock()
	s.send("ready", p.Address())
	go s.keepAlive()
	go s.pump()
	err = shell.Wait()
	if stdout != nil {
		stdout.Close()
		stderr.Close()
	}
	close(s.chunks)
	<-s.drained
	return err
}

func (s *session) keepAlive() {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			timer := time.AfterFunc(12*time.Second, func() { s.cancel(diag.New(diag.Timeout, "服务器长时间未响应，请重新连接")) })
			_, _, err := s.client.SendRequest("keepalive@openssh.com", true, nil)
			timer.Stop()
			if err != nil {
				s.cancel(diag.New(diag.Disconnected, "SSH 连接已断开，请重新连接"))
				return
			}
		}
	}
}

// Write is called by both SSH copy goroutines. Take ownership of the bytes
// before returning to SSH, with room for just four pending reads.
func (s *session) Write(buf []byte) (int, error) {
	s.outputMu.Lock()
	defer s.outputMu.Unlock()
	written := 0
	for len(buf) > 0 {
		n := min(len(buf), 32*1024)
		select {
		case <-s.ctx.Done():
			return written, errClosed
		case s.chunks <- bytes.Clone(buf[:n]):
			written += n
			buf = buf[n:]
		}
	}
	return written, nil
}

// Coalesce rapid, small writes for at most 5 ms. With two outstanding
// batches per tab, a saturated renderer can never create an unbounded dispatch queue.
// Drain the tail before sending the end-of-session event.
func (s *session) pump() {
	defer close(s.drained)
	defer func() {
		if recover() != nil {
			s.cancel(diag.New(diag.Terminal, "终端输出中断，请重新连接"))
		}
	}()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var batch []byte
	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		timer.Stop()
		select {
		case <-s.ctx.Done():
			return false
		case s.outstanding <- struct{}{}:
			s.send("output", batch)
			batch = nil
			return true
		}
	}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
			if !flush() {
				return
			}
		case chunk, ok := <-s.chunks:
			if !ok {
				flush()
				return
			}
			if len(chunk)+len(batch) > 32*1024 && !flush() {
				return
			}
			if len(batch) == 0 {
				batch = chunk
				timer.Reset(5 * time.Millisecond)
			} else {
				batch = append(batch, chunk...)
			}
			if len(batch) >= 24*1024 && !flush() {
				return
			}
		}
	}
}

func (m *Manager) Ack(id string) {
	if s := m.get(id); s != nil {
		select {
		case <-s.outstanding:
		default:
		}
	}
}

func (m *Manager) Input(id, data string) error {
	s, err := m.ready(id)
	if err != nil {
		return err
	}
	if len(data) > 256*1024 {
		return diag.New(diag.Terminal, "单次输入过大，请分段粘贴")
	}
	if s.profile.Encoding == "gb18030" {
		data, err = simplifiedchinese.GB18030.NewEncoder().String(data)
		if err != nil {
			return err
		}
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	_, err = io.WriteString(s.stdin, data)
	return err
}

// Binary carries the legacy xterm mouse protocol without transcoding its coordinates.
func (m *Manager) Binary(id string, data []byte) error {
	s, err := m.ready(id)
	if err != nil {
		return err
	}
	if len(data) > 4096 {
		return diag.New(diag.Terminal, "终端控制序列过长")
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	_, err = s.stdin.Write(data)
	return err
}

func (m *Manager) Resize(id string, cols, rows int) error {
	s, err := m.ready(id)
	if err != nil {
		return err
	}
	return s.shell.WindowChange(dimension(rows, 1000), dimension(cols, 2000))
}
