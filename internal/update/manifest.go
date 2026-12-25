// Package update handles the signed windows-amd64 distribution of HShell.
// No connection profile, GitHub login or SSH material is used by this package.
package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	Project            = "HeGuanhao/HShell"
	Asset              = "HShell.exe"
	ManifestFile       = "HShell-update.json"
	Platform           = "windows-amd64"
	MaxSize      int64 = 64 << 20
	maxMetadata        = 8192
)

var ErrIntegrity = errors.New("更新包签名或内容校验失败，已保留当前版本")

type Manifest struct {
	Version   string   `json:"version"`
	Platform  string   `json:"platform"`
	Size      int64    `json:"size"`
	SHA256    string   `json:"sha256"`
	Changes   []string `json:"changes"`
	Signature string   `json:"signature"`
}

// ChangeLog is also the human-readable source used by the release tool.
// An entry starts with a short notification summary followed by details.
//
//go:embed CHANGELOG.md
var changeLog string

type Entry struct {
	Version string
	Changes []string
}

// History reads only the embedded, offline copy. Publishing fails if a new
// version lacks a summary or its version does not match the newest entry.
func History() []Entry {
	var entries []Entry
	for line := range strings.Lines(changeLog) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "## v"):
			entries = append(entries, Entry{Version: strings.TrimPrefix(line, "## v")})
		case strings.HasPrefix(line, "- ") && len(entries) > 0:
			e := &entries[len(entries)-1]
			e.Changes = append(e.Changes, strings.TrimPrefix(line, "- "))
		}
	}
	return entries
}

func ReleaseNotes(v string) ([]string, error) {
	log := History()
	if len(log) == 0 || log[0].Version != v || !validNotes(log[0].Changes) {
		return nil, errors.New("请先在 internal/update/CHANGELOG.md 顶部填写本版本概览和改动")
	}
	return log[0].Changes, nil
}

func validNotes(lines []string) bool {
	if len(lines) < 2 || len(lines) > 24 || !strings.HasPrefix(lines[0], "概览｜") {
		return false
	}
	for i, s := range lines {
		category, body, ok := strings.Cut(s, "｜")
		if !ok || utf8.RuneCountInString(category) != 2 || (i != 0 && category == "概览") || body == "" || body != strings.TrimSpace(body) || utf8.RuneCountInString(body) > 60 {
			return false
		}
		if i == 0 && utf8.RuneCountInString(body) > 40 {
			return false
		}
		for _, ch := range s {
			if !unicode.IsPrint(ch) || ch == utf8.RuneError {
				return false
			}
		}
	}
	b, err := json.Marshal(lines)
	return err == nil && len(b) <= maxMetadata-1024
}

func (m Manifest) Summary() string {
	if len(m.Changes) == 0 {
		return ""
	}
	return strings.TrimPrefix(m.Changes[0], "概览｜")
}

func version(s string) ([3]int, error) {
	var parts [3]int
	fields := strings.Split(s, ".")
	if len(fields) != len(parts) {
		return parts, ErrIntegrity
	}
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || n > 65535 || strconv.Itoa(n) != f {
			return parts, ErrIntegrity
		}
		parts[i] = n
	}
	return parts, nil
}

func (m Manifest) newer(current string) (bool, error) {
	a, err := version(m.Version)
	if err != nil {
		return false, err
	}
	b, err := version(current)
	if err != nil {
		return false, err
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i], nil
		}
	}
	return false, nil
}

// Payload is shared by the offline publisher and client. The identity, OS,
// architecture, exact version, byte count digest and complete release notes are authenticated.
func (m Manifest) Payload() ([]byte, error) {
	if _, err := version(m.Version); err != nil {
		return nil, err
	}
	if m.Platform != Platform || m.Size < 2 || m.Size > MaxSize || len(m.SHA256) != 64 || strings.ToLower(m.SHA256) != m.SHA256 {
		return nil, ErrIntegrity
	}
	if _, err := hex.DecodeString(m.SHA256); err != nil {
		return nil, ErrIntegrity
	}
	if !validNotes(m.Changes) {
		return nil, ErrIntegrity
	}
	notes, err := json.Marshal(m.Changes)
	if err != nil {
		return nil, ErrIntegrity
	}
	return []byte(fmt.Sprintf("HShell/1\n%s\n%s\n%s\n%d\n%s\n%s\n", Project, m.Platform, m.Version, m.Size, m.SHA256, notes)), nil
}

func releaseKey() ed25519.PublicKey {
	k, _ := base64.StdEncoding.DecodeString(publicKey)
	return ed25519.PublicKey(k)
}

func (m Manifest) verify(key ed25519.PublicKey) error {
	data, e := m.Payload()
	if e != nil {
		return e
	}
	sig, e := base64.StdEncoding.DecodeString(m.Signature)
	if e != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, data, sig) {
		return ErrIntegrity
	}
	return nil
}

// Verify checks a release against the public key embedded in this build.
func (m Manifest) Verify() error { return m.verify(releaseKey()) }

func parse(b []byte, key ed25519.PublicKey) (Manifest, error) {
	var m Manifest
	if len(b) > maxMetadata || json.Unmarshal(b, &m) != nil || m.verify(key) != nil {
		return Manifest{}, ErrIntegrity
	}
	return m, nil
}

func Digest(r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, MaxSize+1))
	if err != nil {
		return "", 0, err
	}
	if n > MaxSize {
		return "", 0, ErrIntegrity
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
