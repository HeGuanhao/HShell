// A throwaway SSH server for the Linux desktop test, never packaged.
package main

import (
	"encoding/json"
	"io"
	"os"

	"github.com/HeGuanhao/HShell/internal/testssh"
)

func main() {
	server, err := testssh.Start(nil)
	if err != nil {
		panic(err)
	}
	defer server.Close()
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"port": server.Port, "secret": server.Password, "fingerprint": server.Fingerprint,
	}); err != nil {
		panic(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}
