// Package profiles owns the on-disk connection book. Nothing in this package
// accepts terminal output, transfer history, or monitoring samples.
package profiles

import (
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/HeGuanhao/HShell/internal/diag"
)

type Profile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	Auth       string `json:"auth"`
	JumpID     string `json:"jumpID,omitempty"`
	KeyPath    string `json:"keyPath"`
	Encoding   string `json:"encoding"`
	StartDir   string `json:"startDir"`
	Group      string `json:"group"`
	LastUsed   int64  `json:"lastUsed"`
	Remembered bool   `json:"remembered"`
}

type Draft struct {
	Profile  Profile `json:"profile"`
	Secret   string  `json:"secret"`
	Remember bool    `json:"remember"`
}

type saved struct {
	Profile
	Protected []byte `json:"protected,omitempty"`
}

type disk struct {
	Version  int               `json:"version"`
	Profiles []saved           `json:"profiles"`
	Groups   []string          `json:"groups,omitempty"`
	Hosts    map[string]string `json:"hosts"`
}

type Store struct {
	mu     sync.Mutex
	path   string
	data   disk
	recent *time.Timer
	dirty  bool
}

var ErrMissing = diag.New(diag.Missing, "找不到这条连接记录，请刷新后重试")

func (p Profile) Address() string {
	return net.JoinHostPort(strings.ToLower(p.Host), strconv.Itoa(p.Port))
}

func normalize(p Profile) (Profile, error) {
	p.Host = strings.TrimSpace(p.Host)
	if strings.HasPrefix(p.Host, "[") && strings.HasSuffix(p.Host, "]") {
		p.Host = strings.TrimSuffix(strings.TrimPrefix(p.Host, "["), "]")
	}
	p.User = strings.TrimSpace(p.User)
	p.Name = strings.TrimSpace(p.Name)
	p.KeyPath = strings.TrimSpace(p.KeyPath)
	p.StartDir = strings.TrimSpace(p.StartDir)
	p.Group = strings.TrimSpace(p.Group)
	if p.Host == "" || len(p.Host) > 255 || strings.ContainsAny(p.Host, "/@\\[]") || strings.IndexFunc(p.Host, unicode.IsSpace) >= 0 {
		return p, diag.New(diag.Profile, "请填写有效的服务器地址，不要包含用户名、端口或协议")
	}
	if strings.Contains(p.Host, ":") {
		ip, _, _ := strings.Cut(p.Host, "%")
		if net.ParseIP(ip) == nil {
			return p, diag.New(diag.Profile, "请单独填写端口，或输入完整的 IPv6 地址")
		}
	}
	if p.User == "" || len(p.User) > 256 {
		return p, diag.New(diag.Profile, "请填写有效的登录用户名")
	}
	if p.Port < 1 || p.Port > 65535 {
		return p, diag.New(diag.Port, "端口范围为 1 至 65535")
	}
	if p.Name == "" {
		p.Name = p.User + "@" + p.Host
	}
	if p.Auth != "password" && p.Auth != "key" && p.Auth != "interactive" && p.Auth != "agent" {
		return p, diag.New(diag.Profile, "不支持的登录方式")
	}
	if p.Auth != "key" {
		p.KeyPath = ""
	} else if !filepath.IsAbs(p.KeyPath) {
		return p, diag.New(diag.Key, "请选择本机私钥文件")
	}
	if p.Encoding != "utf-8" && p.Encoding != "gb18030" {
		return p, diag.New(diag.Profile, "不支持的字符编码")
	}
	for _, s := range []string{p.Host, p.Name, p.User, p.KeyPath, p.StartDir, p.Group} {
		if len(s) > 4096 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return p, diag.New(diag.Profile, "连接信息过长或包含控制字符")
		}
	}
	return p, nil
}

func Load(path string) (*Store, error) {
	var d disk
	legacy, err := ReadConfig(path, &d)
	if err == nil {
		if (d.Version != 1 && d.Version != 2) || d.Profiles == nil || d.Hosts == nil {
			return nil, diag.Errorf(diag.Format, "连接文件格式无效，已保留原文件 %s", path)
		}
		ids := map[string]bool{}
		for i, row := range d.Profiles {
			p, e := normalize(row.Profile)
			if e != nil || p.ID == "" || ids[p.ID] {
				return nil, diag.Errorf(diag.Format, "连接文件中存在无效记录，已保留原文件 %s", path)
			}
			ids[p.ID] = true
			p.Remembered = len(row.Protected) > 0
			d.Profiles[i].Profile = p
		}
		if err = validateRoutes(d.Profiles); err != nil {
			return nil, err
		}
		if err = d.collectGroups(); err != nil {
			return nil, diag.Errorf(diag.Format, "分组信息无效，已保留原文件 %s", path)
		}
		if legacy || d.Version != bookVersion(d.Profiles) {
			d.Version = bookVersion(d.Profiles)
			if err = WriteConfig(path, d); err != nil {
				return nil, diag.Errorf(diag.Protect, "无法加密旧连接记录，已保留原文件: %w", err)
			}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		d = disk{Version: 1, Profiles: []saved{}, Hosts: make(map[string]string)}
	} else {
		return nil, err
	}
	return &Store{path: path, data: d}, nil
}

// Older clients must never silently ignore a jump host and dial a target
// directly. Keep the v1 schema for users who only store legacy login types.
// The outer encrypted envelope is unchanged.
func bookVersion(rows []saved) int {
	for _, p := range rows {
		if p.JumpID != "" || p.Auth == "interactive" || p.Auth == "agent" {
			return 2
		}
	}
	return 1
}

// Mutations use a copy so a failed flush leaves both the live book and the
// last successfully committed file intact.
func (s *Store) commit(d disk) error {
	d.Version = bookVersion(d.Profiles)
	if err := WriteConfig(s.path, d); err != nil {
		return err
	}
	s.data = d
	s.dirty = false
	if s.recent != nil {
		s.recent.Stop()
		s.recent = nil
	}
	return nil
}

func (s *Store) List() []Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]Profile, len(s.data.Profiles))
	for i, r := range s.data.Profiles {
		result[i] = r.Profile
	}
	slices.SortStableFunc(result, func(a, b Profile) int {
		if a.LastUsed > b.LastUsed {
			return -1
		}
		if a.LastUsed < b.LastUsed {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return result
}

func (s *Store) index(id string) int {
	return slices.IndexFunc(s.data.Profiles, func(r saved) bool { return r.ID == id })
}

func sameLogin(a, b Profile) bool {
	return a.Address() == b.Address() && a.User == b.User && a.Auth == b.Auth && a.KeyPath == b.KeyPath && a.JumpID == b.JumpID
}

func (s *Store) Save(in Draft) (Profile, error) {
	p, err := normalize(in.Profile)
	if err != nil {
		return Profile{}, err
	}
	if p.Auth == "agent" || p.Auth == "interactive" {
		in.Secret = ""
		in.Remember = false
	}
	if len(in.Secret) > 65536 {
		return Profile{}, diag.New(diag.Secret, "密码或口令过长")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Group != "" && !slices.Contains(s.data.Groups, p.Group) {
		return Profile{}, errGroupMissing
	}
	row := saved{Profile: p}
	row.LastUsed = 0
	i := s.index(p.ID)
	if p.ID == "" {
		row.ID = rand.Text()
	} else {
		if i < 0 {
			return Profile{}, ErrMissing
		}
		orig := s.data.Profiles[i]
		if sameLogin(orig.Profile, p) {
			row.LastUsed = orig.LastUsed
			if in.Remember && in.Secret == "" {
				row.Protected = orig.Protected
			}
		} else if in.Remember && in.Secret == "" && len(orig.Protected) > 0 {
			return Profile{}, diag.New(diag.Secret, "登录目标已改变，请重新填写密码或取消记住密码")
		}
	}
	if in.Remember && in.Secret != "" {
		input := []byte(in.Secret)
		row.Protected, err = protect(input)
		clear(input)
		if err != nil {
			return Profile{}, diag.Errorf(diag.Protect, "无法加密凭据: %w", err)
		}
	}
	row.Remembered = len(row.Protected) > 0
	d := s.data
	d.Profiles = slices.Clone(d.Profiles)
	if i < 0 {
		d.Profiles = append(d.Profiles, row)
	} else {
		d.Profiles[i] = row
	}
	if err := validateRoutes(d.Profiles); err != nil {
		return Profile{}, err
	}
	if err := s.commit(d); err != nil {
		return Profile{}, err
	}
	return row.Profile, nil
}

func (s *Store) Resolve(id, secret string) (Profile, string, error) {
	return s.resolve(id, secret, false)
}

// ResolveDraft never saves an edit. A remembered credential is usable only
// for the exact original login (including the jump route and key file).
func (s *Store) ResolveDraft(in Draft) (Profile, string, error) {
	p, err := normalize(in.Profile)
	if err != nil {
		return Profile{}, "", err
	}
	if p.Auth == "agent" || p.Auth == "interactive" {
		in.Secret, in.Remember = "", false
	}
	if len(in.Secret) > 65536 {
		return Profile{}, "", diag.New(diag.Secret, "密码或口令过长")
	}
	row := saved{Profile: p}
	if p.ID != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		i := s.index(p.ID)
		if i < 0 {
			return Profile{}, "", ErrMissing
		}
		old := s.data.Profiles[i]
		if in.Remember && in.Secret == "" && len(old.Protected) > 0 {
			if !sameLogin(old.Profile, p) {
				return Profile{}, "", diag.New(diag.Secret, "登录目标已改变，请重新填写密码或口令后再测试")
			}
			row.Protected = old.Protected
		}
	}
	return resolveCredential(row, in.Secret, false)
}
func (s *Store) ResolveHop(id string) (Profile, string, error) { return s.resolve(id, "", true) }
func (s *Store) resolve(id, secret string, allowPrompt bool) (Profile, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return Profile{}, "", ErrMissing
	}
	return resolveCredential(s.data.Profiles[i], secret, allowPrompt)
}
func resolveCredential(row saved, secret string, allowPrompt bool) (Profile, string, error) {
	if secret == "" && len(row.Protected) > 0 {
		b, err := unprotect(row.Protected)
		if err != nil {
			return Profile{}, "", diag.New(diag.Decrypt, "当前账户无法解密，请编辑记录并重新输入密码或口令")
		}
		secret = string(b)
		clear(b)
	}
	if !allowPrompt && row.Auth == "password" && secret == "" {
		return Profile{}, "", diag.New(diag.Secret, "请先输入登录密码")
	}
	return row.Profile, secret, nil
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return ErrMissing
	}
	d := s.data
	d.Profiles = slices.Delete(slices.Clone(d.Profiles), i, i+1)
	if err := validateRoutes(d.Profiles); err != nil {
		return diag.New(diag.Route, "该连接仍被用作跳板机，请先修改依赖它的连接")
	}
	return s.commit(d)
}

func (s *Store) Touch(p Profile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(p.ID)
	if i < 0 || !sameLogin(s.data.Profiles[i].Profile, p) {
		return nil
	}
	d := s.data
	d.Profiles = slices.Clone(d.Profiles)
	d.Profiles[i].LastUsed = time.Now().UnixMilli()
	return s.commit(d)
}

// RecordUse is the only delayed mutation. Credentials and trust changes
// still synchronously commit the complete book, including outstanding times.
func (s *Store) RecordUse(p Profile, warn func(error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(p.ID)
	if i < 0 || !sameLogin(s.data.Profiles[i].Profile, p) {
		return
	}
	s.data.Profiles[i].LastUsed = time.Now().UnixMilli()
	s.dirty = true
	if s.recent == nil {
		s.recent = time.AfterFunc(1500*time.Millisecond, func() {
			if err := s.FlushRecent(); err != nil && warn != nil {
				warn(err)
			}
		})
	}
}
func (s *Store) FlushRecent() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return nil
	}
	if s.recent != nil {
		s.recent.Stop()
		s.recent = nil
	}
	return s.commit(s.data)
}
func (s *Store) Directory() string { return filepath.Dir(s.path) }

func (s *Store) Fingerprint(address string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Hosts[address]
}

// Trust uses compare-and-swap so two simultaneous handshakes cannot silently
// replace a pin that was accepted in a different window.
func (s *Store) Trust(address, previous, fingerprint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.data.Hosts[address]
	if current == fingerprint {
		return nil
	}
	if current != previous {
		return diag.New(diag.Fingerprint, "其他会话已更新主机指纹，请重新连接")
	}
	d := s.data
	d.Hosts = make(map[string]string, len(s.data.Hosts)+1)
	for k, v := range s.data.Hosts {
		d.Hosts[k] = v
	}
	d.Hosts[address] = fingerprint
	return s.commit(d)
}
