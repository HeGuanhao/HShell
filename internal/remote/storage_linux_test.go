package remote

import (
	"os"
	"testing"
)

// Remote tests save real transfer checkpoints. Keep the test key out of
// the developer's Linux data directory even when go test is run directly.
func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "hshell-remote-key-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(root)
	if err := os.Setenv("XDG_DATA_HOME", root); err != nil {
		panic(err)
	}
	m.Run()
}
