// Package profiles owns the on-disk connection book. Nothing in this package
// accepts terminal output, transfer history, or monitoring samples.
package profiles

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Profile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	Auth       string `json:"auth"`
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
	Hosts    map[string]string `json:"hosts"`
}

type Store struct {
	mu   sync.Mutex
	path string
	data disk
}

var ErrMissing = errors.New("找不到这条连接记录，请刷新后重试")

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
		return p, errors.New("请填写有效的服务器地址，不要包含用户名、端口或协议")
	}
	if strings.Contains(p.Host, ":") {
		ip, _, _ := strings.Cut(p.Host, "%")
		if net.ParseIP(ip) == nil {
			return p, errors.New("请单独填写端口，或输入完整的 IPv6 地址")
		}
	}
	if p.User == "" || len(p.User) > 256 {
		return p, errors.New("请填写有效的登录用户名")
	}
	if p.Port < 1 || p.Port > 65535 {
		return p, errors.New("端口范围为 1 至 65535")
	}
	if p.Name == "" {
		p.Name = p.User + "@" + p.Host
	}
	if p.Auth != "password" && p.Auth != "key" {
		return p, errors.New("不支持的登录方式")
	}
	if p.Auth == "password" {
		p.KeyPath = ""
	} else if !filepath.IsAbs(p.KeyPath) {
		return p, errors.New("请选择本机私钥文件")
	}
	if p.Encoding != "utf-8" && p.Encoding != "gb18030" {
		return p, errors.New("不支持的字符编码")
	}
	for _, s := range []string{p.Host, p.Name, p.User, p.KeyPath, p.StartDir, p.Group} {
		if len(s) > 4096 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return p, errors.New("连接信息过长或包含控制字符")
		}
	}
	return p, nil
}

func Load(path string) (*Store, error) {
	b, err := os.ReadFile(path)
	d := disk{Version: 1, Profiles: []saved{}, Hosts: make(map[string]string)}
	if err == nil {
		if err = json.Unmarshal(b, &d); err != nil || d.Version != 1 || d.Hosts == nil {
			return nil, fmt.Errorf("连接文件格式无效，已保留原文件 %s", path)
		}
		ids := map[string]bool{}
		for i, row := range d.Profiles {
			p, e := normalize(row.Profile)
			if e != nil || p.ID == "" || ids[p.ID] {
				return nil, fmt.Errorf("连接文件中存在无效记录，已保留原文件 %s", path)
			}
			ids[p.ID] = true
			p.Remembered = len(row.Protected) > 0
			d.Profiles[i].Profile = p
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return &Store{path: path, data: d}, nil
}

// Mutations use a copy so a failed flush leaves both the live book and the
// last successfully committed file intact.
func (s *Store) commit(d disk) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".connections-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), s.path)
	}
	if err == nil {
		s.data = d
	}
	return err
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
	return a.Address() == b.Address() && a.User == b.User && a.Auth == b.Auth && a.KeyPath == b.KeyPath
}

func (s *Store) Save(in Draft) (Profile, error) {
	p, err := normalize(in.Profile)
	if err != nil {
		return Profile{}, err
	}
	if len(in.Secret) > 65536 {
		return Profile{}, errors.New("密码或口令过长")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
			return Profile{}, errors.New("登录目标已改变，请重新填写密码或取消记住密码")
		}
	}
	if in.Remember && in.Secret != "" {
		row.Protected, err = protect([]byte(in.Secret))
		if err != nil {
			return Profile{}, fmt.Errorf("Windows 无法加密凭据: %w", err)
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
	if err := s.commit(d); err != nil {
		return Profile{}, err
	}
	return row.Profile, nil
}

func (s *Store) Resolve(id, secret string) (Profile, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return Profile{}, "", ErrMissing
	}
	row := s.data.Profiles[i]
	if secret == "" && len(row.Protected) > 0 {
		b, err := unprotect(row.Protected)
		if err != nil {
			return Profile{}, "", errors.New("无法用当前 Windows 账户解密，请编辑记录并重新输入密码或口令")
		}
		secret = string(b)
		clear(b)
	}
	if row.Auth == "password" && secret == "" {
		return Profile{}, "", errors.New("请先输入登录密码")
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
		return errors.New("其他会话已更新主机指纹，请重新连接")
	}
	d := s.data
	d.Hosts = make(map[string]string, len(s.data.Hosts)+1)
	for k, v := range s.data.Hosts {
		d.Hosts[k] = v
	}
	d.Hosts[address] = fingerprint
	return s.commit(d)
}
