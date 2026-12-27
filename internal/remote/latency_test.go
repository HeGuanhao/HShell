package remote

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
)

// Delay delivery of each packet by the same amount. Waiting on a timer
// after every write would limit the link to a single in-flight packet.
func delayStream(dst, src net.Conn, d time.Duration) {
	type packet struct {
		data []byte
		due  time.Time
	}
	packets := make(chan packet, 128)
	done := make(chan struct{})
	go func() {
		defer close(packets)
		buf := make([]byte, 64<<10)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				p := packet{bytes.Clone(buf[:n]), time.Now().Add(d)}
				select {
				case packets <- p:
				case <-done:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	defer close(done)
	defer src.Close()
	defer dst.Close()
	for p := range packets {
		time.Sleep(time.Until(p.due))
		if _, err := dst.Write(p.data); err != nil {
			return
		}
	}
}

func delayedFixture(t *testing.T, delay time.Duration) *fixture {
	t.Helper()
	f := setup(t, false)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		src, err := l.Accept()
		if err != nil {
			return
		}
		dst, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(f.server.Port)), 3*time.Second)
		if err != nil {
			src.Close()
			return
		}
		go delayStream(src, dst, delay)
		delayStream(dst, src, delay)
	}()
	f.p.Port = l.Addr().(*net.TCPAddr).Port
	f.p, err = f.m.book.Save(profiles.Draft{Profile: f.p})
	if err != nil {
		t.Fatal(err)
	}
	f.open("perf", f.server.Password, true)
	return f
}

func TestTransferLatency(t *testing.T) {
	if os.Getenv("HSHELL_TRANSFER_BENCH") != "1" {
		t.Skip("opt-in loopback transfer measurement")
	}
	f := delayedFixture(t, 8*time.Millisecond)
	if value := os.Getenv("HSHELL_TRANSFER_BENCH_LIMIT"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > MaxParallelTransfers {
			t.Fatalf("invalid benchmark limit: %q", value)
		}
		f.m.SetTransferLimit(n)
	}
	dir := t.TempDir()
	for _, work := range []struct{ count, size int }{{36, 16 << 10}, {1, 12<<20 + 67}} {
		files := make([]string, work.count)
		for i := range files {
			files[i] = filepath.Join(dir, fmt.Sprintf("fixture-%d-%03d.bin", work.count, i))
			data := bytes.Repeat([]byte{byte(i + 1)}, work.size)
			if err := os.WriteFile(files[i], data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, direction := range []string{"upload", "download"} {
			start := time.Now()
			for _, name := range files {
				var err error
				if direction == "upload" {
					err = f.m.Upload("perf", "/tmp", name)
				} else {
					err = f.m.Download("perf", "/tmp/"+filepath.Base(name), name+".download")
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			seen := make(map[string]bool)
			for range files {
				tr := f.settled()
				if tr.State != "done" || tr.Total != int64(work.size) || seen[tr.ID] {
					t.Fatal(tr)
				}
				seen[tr.ID] = true
			}
			t.Logf("8 ms per direction · %s %d x %d bytes: %v", direction, work.count, work.size, time.Since(start).Round(time.Millisecond))
		}
		for _, name := range files {
			before, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(name + ".download")
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("round trip mismatch", name, err)
			}
		}
	}
	if tasks, err := f.m.Recover("perf"); err != nil || len(tasks) != 0 {
		t.Fatal("incomplete transfers", err)
	}
	if err := f.m.Input("perf", "active"); err != nil {
		t.Fatal(err)
	}
	f.readUntil("active")
}
