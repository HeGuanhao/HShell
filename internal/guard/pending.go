package guard

import "strings"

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
		"rm unlink rmdir shred truncate mv cp tee find dd of mkfs wipefs blkdiscard mkswap " +
			"sudo doas env command exec nohup busybox xargs time nice sh bash dash zsh ksh ash eval " +
			"-rf -fr -r -R -Rf -fR -f --recursive --no-preserve-root -- -u -g -n -c -lc -delete -exec -execdir -ok -okdir " +
			"HOME root home Users var opt srv tmp mnt media run sys proc dev null stdout stderr etc boot bin sbin lib lib64 usr System Windows " +
			". .. .ssh .gnupg .aws .kube .git .config .env .profile .bashrc .zshrc .bash_profile authorized_keys id_rsa id_ed25519 id_ecdsa known_hosts") {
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
func (p *Pending) Check(suffix string) Risk {
	if p.overflow {
		return Complex
	}
	if len(p.line) == 0 {
		return ""
	}
	return Check(string(p.line) + suffix)
}
