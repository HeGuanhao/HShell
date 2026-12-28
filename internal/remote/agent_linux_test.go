package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/testssh"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Exercise the local agent protocol without touching a real user's socket.
func TestLinuxSocketAgentLogin(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "relative")
	if _, _, err := localAgent(t.Context()); err == nil {
		t.Fatal("accepted relative agent path")
	}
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
	ring := agent.NewKeyring()
	if err = ring.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "agent")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = agent.ServeAgent(ring, conn)
	}()
	t.Setenv("SSH_AUTH_SOCK", socket)
	method, closeAgent, err := localAgent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer closeAgent()
	client, err := ssh.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", server.Port), &ssh.ClientConfig{
		User: "demo", Auth: []ssh.AuthMethod{method}, Timeout: 5 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != server.Fingerprint {
				return errors.New("changed test host")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.Close()
	closeAgent()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("agent socket not closed")
	}
}
