package main

import (
	"fmt"
	"strings"
	"testing"
)

// Keep the width and SGR patterns representative while varying the payload.
// Each iteration appends 120 distinct rows to an already full scrollback.
func BenchmarkHistory(b *testing.B) {
	for _, tc := range []struct{ name, line string }{
		{"ASCII", "%06d " + strings.Repeat("x", 92) + "\r\n"},
		{"ANSI-CJK", "\x1b[32m%06d " + strings.Repeat("y", 85) + "中文好\x1b[0m\r\n"},
		{"Mixed", "\x1b[1;37m%06d\x1b[0m \x1b[32mINFO\x1b[0m 文件传输任务 \x1b[38;2;4;90;207m" + strings.Repeat("a", 48) + "\x1b[0m\r\n"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var sb strings.Builder
			for i := range 120 {
				fmt.Fprintf(&sb, tc.line, i)
			}
			block := []byte(sb.String())
			tab := newSession(blank(), 120, 24, 1000)
			defer tab.close()
			for range 10 {
				_, _ = tab.term.Write(block)
			}
			if tab.term.ScrollbackLen() != 1000 {
				b.Fatal("scrollback was not filled")
			}
			b.SetBytes(int64(len(block)))
			b.ReportAllocs()
			for b.Loop() {
				_, _ = tab.term.Write(block)
			}
		})
	}
}
