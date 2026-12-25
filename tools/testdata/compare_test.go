package differential

import (
	"math/rand/v2"
	"strings"
	"testing"

	base "charm.land/cvt"
	next "hshell.test/patched"
)

func TestRenderingAgainstPinnedCVT(t *testing.T) {
	data := []string{"\r\n", "abc", "\x1b[0m", "\x1b[32m", "甲乙", "中文👋", "e\u0301", "a   b", "\r\n", strings.Repeat("字abc", 180), "\x1b[1;34mRED\x1b[m", "\x1b]8;;https://example.invalid\a链接\x1b]8;;\a", "\x1b[?1049h临时\x1b[?1049l", "\x1b[2K\r", "\x1b[2J", strings.Repeat("b", 240), "\r\n\r\n", "\x1b[8mhidden\x1b[0m"}
	data = append(data, "\x1b[?7lno-wrap"+strings.Repeat("a", 160)+"\x1b[?7h", "1234567890", "\r\x1b[4Cxyz中文", "\x1b[38;2;5;23;34mtrue-color\x1b[0m", "\r\x1b[4hINSERTED\x1b[4l")
	var diffs int
	for seed := range 80 {
		rng := rand.New(rand.NewPCG(uint64(seed), 12))
		x, y := base.NewEmulator(32, 9), next.NewEmulator(32, 9)
		x.SetScrollbackSize(120)
		y.SetScrollbackSize(120)
		y.TextOnly()
		for tick := range 90 {
			for j := 0; j < 6; j++ {
				b := []byte(data[rng.IntN(len(data))])
				if tick%3 == 0 && len(b) > 2 {
					cut := 1 + rng.IntN(len(b)-1)
					x.Write(b[:cut])
					y.Write(b[:cut])
					b = b[cut:]
				}
				x.Write(b)
				y.Write(b)
			}
			w, h := 12+rng.IntN(120), 2+rng.IntN(25)
			x.Resize(w, h)
			y.Resize(w, h)
			if x.CursorPosition() != y.CursorPosition() || x.ScrollbackLen() != y.ScrollbackLen() || x.Render() != y.Render() {
				diffs++
				if diffs < 6 {
					t.Logf("seed=%d tick=%d dims %d,%d cursor %v/%v history %d/%d text=%t", seed, tick, w, h, x.CursorPosition(), y.CursorPosition(), x.ScrollbackLen(), y.ScrollbackLen(), x.Render() == y.Render())
				}
				break
			}
			for i := range x.ScrollbackLen() {
				p, q := x.Scrollback().Line(i), y.Scrollback().Line(i)
				if len(p) != len(q) {
					t.Fatalf("seed=%d tick=%d line=%d len=%d/%d", seed, tick, i, len(p), len(q))
				}
				for j := range p {
					if p[j] != q[j] {
						t.Fatalf("seed=%d tick=%d line=%d col=%d cell %v/%v", seed, tick, i, j, p[j], q[j])
					}
				}
			}
		}
		x.Close()
		y.Close()
	}
	if diffs > 0 {
		t.Fatalf("mismatched seeds %d", diffs)
	}
}
