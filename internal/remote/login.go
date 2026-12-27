package remote

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/HeGuanhao/HShell/internal/profiles"
	"golang.org/x/crypto/ssh"
)

type Question struct {
	Token, Address, User, Instruction, Prompt string
}

type answer struct {
	value string
	ok    bool
}

func promptText(s string) string {
	r := []rune(strings.ToValidUTF8(s, "�"))
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return ' '
		}
		return c
	}, string(r[:min(512, len(r))])))
}

// Responses are bound to one question in one session. They bypass terminal
// input, logging, command history, the profile book and jump credentials.
func (s *session) ask(root net.Conn, p profiles.Profile, info, prompt string) (string, error) {
	if err := root.SetDeadline(time.Time{}); err != nil {
		return "", err
	}
	defer func() { root.SetDeadline(time.Now().Add(20 * time.Second)) }()
	q := Question{rand.Text(), p.Address(), p.User, promptText(info), promptText(prompt)}
	reply := make(chan answer, 1)
	s.questionMu.Lock()
	s.token, s.reply = q.Token, reply
	s.questionMu.Unlock()
	defer func() {
		s.questionMu.Lock()
		s.token, s.reply = "", nil
		s.questionMu.Unlock()
	}()
	s.send("question", q)
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	select {
	case <-s.ctx.Done():
		return "", context.Cause(s.ctx)
	case <-timer.C:
		return "", diag.New(diag.Challenge, "等待交互式认证超时")
	case a := <-reply:
		if !a.ok {
			return "", diag.New(diag.Challenge, "用户取消认证")
		}
		return a.value, nil
	}
}

func (m *Manager) Respond(id, token, value string, accept bool) error {
	s := m.get(id)
	if s == nil {
		return errClosed
	}
	s.questionMu.Lock()
	defer s.questionMu.Unlock()
	if s.reply == nil || s.token != token || s.ctx.Err() != nil {
		return diag.New(diag.Challenge, "认证请求已失效")
	}
	s.reply <- answer{value, accept}
	s.reply = nil
	return nil
}

type loginStep struct {
	p      profiles.Profile
	secret string
}

func (s *session) route(secret string) ([]loginStep, error) {
	steps := []loginStep{{s.profile, secret}}
	for ref := s.profile.JumpID; ref != ""; {
		if len(steps) > profiles.MaxJumpHosts || slices.ContainsFunc(steps, func(h loginStep) bool { return h.p.ID == ref }) {
			return nil, diag.New(diag.Route, "跳板链过长或有循环")
		}
		p, pass, err := s.owner.book.ResolveHop(ref)
		if err != nil {
			return nil, diag.Errorf(diag.Route, "无法读取跳板连接: %w", err)
		}
		steps = append(steps, loginStep{p, pass})
		ref = p.JumpID
	}
	slices.Reverse(steps)
	return steps, nil
}

// Deadlines belong to the underlying TCP socket. SSH direct-tcpip channels
// do not implement SetDeadline. Each hop still gets a distinct host-key check.
func (s *session) login(root net.Conn, conn net.Conn, hop loginStep) (*ssh.Client, error) {
	p := hop.p
	var methods []ssh.AuthMethod
	switch p.Auth {
	case "password":
		if hop.secret != "" {
			methods = append(methods, ssh.Password(hop.secret))
		} else {
			methods = append(methods, ssh.PasswordCallback(func() (string, error) { return s.ask(root, p, "跳板机登录", "请输入密码") }))
		}
	case "key":
		keys, err := privateKey(p, hop.secret)
		if errors.Is(err, errSecret) && p.ID != s.profile.ID {
			pass, e := s.ask(root, p, "本地跳板机私钥", "请输入私钥口令")
			if e != nil {
				return nil, e
			}
			keys, err = privateKey(p, pass)
		}
		if err != nil {
			return nil, err
		}
		methods = append(methods, keys...)
	case "agent":
		method, closeAgent, err := localAgent(s.ctx)
		if err != nil {
			return nil, err
		}
		defer closeAgent()
		methods = append(methods, method)
	case "interactive":
	default:
		return nil, diag.New(diag.Auth, "未知的 SSH 认证方式")
	}
	rounds := 0
	methods = append(methods, ssh.KeyboardInteractive(func(_ string, instruction string, prompts []string, echo []bool) ([]string, error) {
		rounds++
		if len(prompts) > 8 || len(prompts) != len(echo) || rounds > 8 {
			return nil, diag.New(diag.Challenge, "交互式认证请求过多或格式无效")
		}
		out := make([]string, len(prompts))
		for i, prompt := range prompts {
			v, err := s.ask(root, p, instruction, prompt)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}))
	// HostKeyCallback may run again on rekey. Never rebind a live
	// connection or change its transfer identity after authentication.
	var pinned string
	cfg := &ssh.ClientConfig{User: p.User, Auth: methods, HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(k)
		if pinned != "" {
			if pinned != fp {
				return diag.New(diag.Fingerprint, "当前会话的服务器密钥已改变，必须重新连接")
			}
			return nil
		}
		if err := s.checkHost(root, p, k); err != nil {
			return err
		}
		pinned = fp
		if p.ID == s.profile.ID {
			s.fingerprint = fp
		}
		return nil
	}}
	if err := root.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return nil, err
	}
	c, channels, requests, err := ssh.NewClientConn(conn, p.Address(), cfg)
	if err != nil {
		return nil, err
	}
	return ssh.NewClient(c, channels, requests), nil
}

func (s *session) establish(secret string) (net.Conn, func(), error) {
	steps, err := s.route(secret)
	if err != nil {
		return nil, nil, err
	}
	dialer := net.Dialer{Timeout: 12 * time.Second, KeepAlive: 20 * time.Second}
	root, err := dialer.DialContext(s.ctx, "tcp", steps[0].p.Address())
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(s.ctx, func() { root.Close() })
	closeRoute := func() { stop(); root.Close() }
	success := false
	defer func() {
		if !success {
			closeRoute()
		}
	}()
	var client *ssh.Client
	for i, step := range steps {
		conn := root
		if i > 0 {
			if err = root.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
				return nil, nil, err
			}
			conn, err = client.Dial("tcp", step.p.Address())
			if err != nil {
				return nil, nil, diag.Errorf(diag.Jump, "跳板机无法连接 %s: %w", step.p.Address(), err)
			}
		}
		client, err = s.login(root, conn, step)
		if err != nil {
			if i < len(steps)-1 {
				return nil, nil, diag.Errorf(diag.Jump, "跳板机 %s 认证失败: %w", step.p.Address(), err)
			}
			return nil, nil, err
		}
	}
	s.client = client
	success = true
	return root, closeRoute, nil
}
