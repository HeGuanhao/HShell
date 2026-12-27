package remote

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/sys/windows"
)

// Use only the local Windows OpenSSH service. Never request agent forwarding.
func localAgent(ctx context.Context) (ssh.AuthMethod, func(), error) {
	return agentPipe(ctx, `\\.\pipe\openssh-ssh-agent`)
}
func agentPipe(ctx context.Context, pipe string) (ssh.AuthMethod, func(), error) {
	name, _ := windows.UTF16PtrFromString(pipe)
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return nil, nil, diag.New(diag.Agent, "无法连接 Windows OpenSSH Agent，请确认 ssh-agent 已运行且已加载私钥")
	}
	f := os.NewFile(uintptr(h), pipe)
	if f == nil {
		windows.CloseHandle(h)
		return nil, nil, diag.New(diag.Agent, "无法打开 Windows OpenSSH Agent")
	}
	stop := context.AfterFunc(ctx, func() { f.Close() })
	// Request one signature at a time. Exposing io.Closer would enable
	// x/crypto's full-duplex pipeline, racing Read/Write on the shared
	// Windows file offset. The caller still owns cancellation and Close.
	client := agent.NewClient(struct{ io.ReadWriter }{f})
	return ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
		if err := f.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			return nil, err
		}
		signers, err := client.Signers()
		if err == nil && len(signers) == 0 {
			err = diag.New(diag.Agent, "OpenSSH Agent 未加载密钥")
		}
		return signers, err
	}), func() { stop(); f.Close() }, nil
}
