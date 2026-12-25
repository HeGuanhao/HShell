package transcript

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncryptedRotationAndRedaction(t *testing.T) {
	root := t.TempDir()
	ch := make(chan []byte, 6)
	ch <- []byte(strings.Repeat(strings.Repeat("R", 4090)+"\r\n", 620))
	ch <- []byte("中文正常输出\npass")
	ch <- []byte("word=hunter2\r\n\x1b[8mhidden")
	ch <- []byte("-field\x1b[0m\r\n\x1b]52;c;clipboard-content\x07\n-----BEGIN PRIVATE KEY-----\nconfidential\n-----END PRIVATE KEY-----\n")
	ch <- []byte("incomplete-key")
	close(ch)
	if err := Run(root, ch); err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadDir(filepath.Join(root, "logs"))
	if err != nil || len(list) != pages {
		t.Fatal(len(list), err)
	}
	for i := range pages {
		b, err := os.ReadFile(pagePath(root, i))
		if err != nil || len(b) > 128<<10 || bytes.Contains(b, []byte("中文")) || bytes.Contains(b, []byte("hunter2")) {
			t.Fatal("plaintext or oversized block", i, err)
		}
	}
	out, err := Recent(root)
	if err != nil || !strings.Contains(out, "中文正常输出") {
		t.Fatal(err)
	}
	for _, v := range []string{"hunter2", "hidden-field", "confidential", "clipboard-content", "incomplete-key"} {
		if strings.Contains(out, v) {
			t.Fatal("sensitive text captured", v)
		}
	}
}
