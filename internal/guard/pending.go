package guard

import (
	"bytes"
	"strings"
)

// Pending covers the gap between typing/pasting and remote echo. It only
// keeps a bounded projection of syntax and known words. Unrecognised words
// collapse to _. This is private to a tab and is never added to history.
type Pending struct {
	line          []byte
	start, masked int
	overflow      bool
}

var prefixes = func() map[string]bool {
	m := make(map[string]bool)
	for _, word := range strings.Fields(
		"rm rmdir find " +
			"sudo doas env command exec nohup busybox xargs time nice sh bash dash zsh ksh ash eval " +
			"-rf -fr -r -R -Rf -fR -ri -ir -rv -vr -rfv -frv -f -d -p --parents --dir --recursive --no-preserve-root --help --version -- " +
			"-u -g -n -c -lc -delete -exec -execdir -ok -okdir -type -mindepth -name -iname d f 0 1 2 . ..") {
		for i := 1; i <= len(word); i++ {
			m[word[:i]] = true
		}
	}
	return m
}()

const separators = " \t/;|&'\"\\$(){}<>~#*?[]="

func (p *Pending) Clear() {
	clear(p.line)
	*p = Pending{}
}
func (p *Pending) Add(s string) {
	for _, r := range s {
		switch r {
		case '\r', '\n', 3, 21:
			p.Clear()
			continue
		case '\b', 127:
			p.Backspace()
			continue
		}
		if p.overflow || len(p.line) >= 4096 {
			p.overflow = true
			continue
		}
		if strings.ContainsRune(separators, r) {
			p.line = append(p.line, byte(r))
			p.start, p.masked = len(p.line), 0
			continue
		}
		if p.masked > 0 {
			p.masked++
			continue
		}
		if r < 128 {
			p.line = append(p.line, byte(r))
			if prefixes[string(p.line[p.start:])] {
				continue
			}
		}
		p.masked = len(p.line) - p.start
		if r >= 128 {
			p.masked++
		}
		clear(p.line[p.start:])
		p.line = append(p.line[:p.start], '_')
	}
}
func (p *Pending) Backspace() {
	if p.overflow || len(p.line) == 0 {
		return
	}
	if p.masked > 1 {
		p.masked--
		return
	}
	p.line[len(p.line)-1] = 0
	p.line = p.line[:len(p.line)-1]
	p.start = strings.LastIndexAny(string(p.line), separators) + 1
	p.masked = 0
	if p.start < len(p.line) && p.line[p.start] == '_' {
		p.masked = 1
	}
}

// Check reconciles the current display with input that might not have
// been echoed yet. Prefer a complete echo over a lossy projection. A slow
// server may only show "/work" when the user submits "/work/cache".
func (p *Pending) Check(visible, suffix string) Risk {
	if !p.overflow && len(p.line) != 0 {
		var echo Pending
		echo.Add(visible)
		if !echo.overflow && bytes.Equal(echo.line, p.line) {
			return Check(visible + suffix)
		}
		risk := Check(string(p.line) + suffix)
		if risk != "" || !echo.overflow && bytes.HasPrefix(p.line, echo.line) {
			return risk
		}
	} else if visible != "" && suffix != "" {
		// The row could be unrecognised prompt text or old output. A
		// self-contained submission must still be checked in that case.
		if risk := Check(suffix); risk != "" {
			return risk
		}
	}
	return Check(visible + suffix)
}
