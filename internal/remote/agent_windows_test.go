package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/testssh"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/sys/windows"
)

// A unique, throwaway local pipe and identity. Never inspect the user's agent.
func TestWindowsNamedPipeAgentLogin(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	remoteKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	server, err := testssh.Start(remoteKey)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	keyring := agent.NewKeyring()
	if err = keyring.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatal(err)
	}
	pipe := `\\.\pipe\hshell-test-` + rand.Text()
	name, _ := windows.UTF16PtrFromString(pipe)
	handle, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 65536, 65536, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := windows.ConnectNamedPipe(handle, nil)
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			windows.CloseHandle(handle)
			return
		}
		f := os.NewFile(uintptr(handle), pipe)
		defer f.Close()
		_ = agent.ServeAgent(keyring, f)
	}()
	method, closeAgent, err := agentPipe(t.Context(), pipe)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAgent()
	client, err := ssh.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", server.Port), &ssh.ClientConfig{User: "demo", Auth: []ssh.AuthMethod{method}, Timeout: 5 * time.Second, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if ssh.FingerprintSHA256(key) != server.Fingerprint {
			return errors.New("changed test host")
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	client.Close()
	closeAgent()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("agent pipe not closed")
	}
}
