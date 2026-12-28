package remote

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Use the local agent socket only. Nothing is forwarded to the remote host.
func localAgent(ctx context.Context) (ssh.AuthMethod, func(), error) {
	socket := os.Getenv("SSH_AUTH_SOCK")
	if !filepath.IsAbs(socket) {
		return nil, nil, diag.New(diag.Agent, "请启动 ssh-agent 并设置 SSH_AUTH_SOCK")
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, diag.New(diag.Agent, "无法连接 SSH_AUTH_SOCK 指定的本机代理")
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	client := agent.NewClient(conn)
	return ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
		if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			return nil, err
		}
		signers, err := client.Signers()
		if err == nil && len(signers) == 0 {
			err = diag.New(diag.Agent, "ssh-agent 未加载密钥")
		}
		return signers, err
	}), func() { stop(); conn.Close() }, nil
}
