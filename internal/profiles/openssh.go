package profiles

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/HeGuanhao/HShell/internal/diag"
)

const MaxJumpHosts = 4

func validateRoutes(rows []saved) error {
	parents := make(map[string]string, len(rows))
	for _, p := range rows {
		if _, exists := parents[p.ID]; p.ID == "" || exists {
			return diag.New(diag.Profile, "连接标识重复或无效")
		}
		parents[p.ID] = p.JumpID
	}
	for id := range parents {
		current := id
		for depth := 0; current != ""; depth++ {
			if depth > MaxJumpHosts {
				return diag.Errorf(diag.Route, "跳板链存在循环或超过 %d 跳", MaxJumpHosts)
			}
			next, ok := parents[current]
			if !ok {
				return diag.New(diag.Route, "找不到跳板机，请重新选择")
			}
			current = next
		}
	}
	return nil
}

type ImportPlan struct {
	Profiles []Profile
	Skipped  int
}
type sshBlock struct {
	names   []string
	options map[string]string
}

func configToken(s string) bool {
	return s != "" && !strings.HasPrefix(s, "-") && !strings.ContainsAny(s, "*?!#%=\"'\\`$~,;[]") &&
		strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// Recognize only literal hosts and connection options. Never execute or
// traverse Include, Match exec, LocalCommand, ProxyCommand or IdentityFile.
func ParseOpenSSH(r io.Reader, defaultUser string) (ImportPlan, error) {
	var out ImportPlan
	data, err := io.ReadAll(io.LimitReader(r, (1<<20)+1))
	if err != nil {
		return out, err
	}
	if len(data) > 1<<20 || !utf8.Valid(data) {
		return out, diag.New(diag.OpenSSH, "请选择不超过 1 MiB 的 UTF-8 OpenSSH 配置")
	}
	scanner := bufio.NewScanner(strings.NewReader(strings.TrimPrefix(string(data), "\ufeff")))
	blocks := []sshBlock{{[]string{"*"}, map[string]string{}}}
	current := &blocks[0]
	aliases := 0
	for scanner.Scan() {
		line, _, _ := strings.Cut(scanner.Text(), "#")
		line = strings.TrimSpace(line)
		i := strings.IndexAny(line, " \t=")
		if i < 0 {
			continue
		}
		key := strings.ToLower(line[:i])
		value := strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line[i:]), "=")), "\"")
		switch key {
		case "host":
			if len(blocks) >= 2049 {
				return out, diag.New(diag.OpenSSH, "单次最多解析 2048 个 Host 块")
			}
			names := strings.Fields(value)
			aliases += len(names)
			if len(names) == 0 || aliases > 4096 {
				return out, diag.New(diag.OpenSSH, "Host 别名为空或超过 4096 项")
			}
			blocks = append(blocks, sshBlock{names, map[string]string{}})
			current = &blocks[len(blocks)-1]
		case "include":
			return out, diag.New(diag.OpenSSH, "不自动展开 Include，请仅导入独立的配置片段")
		case "match":
			current = nil
			out.Skipped++
		case "hostname", "port", "user", "proxyjump", "proxycommand":
			if current == nil || slices.ContainsFunc(current.names, func(v string) bool { return v != "*" && !configToken(v) }) {
				return out, diag.New(diag.OpenSSH, "Match 或复杂 Host 模式中包含连接参数，请先拆分为单独的 Host 记录，避免遗漏跳板或连错主机")
			}
			if value == "" {
				return out, diag.Errorf(diag.OpenSSH, "OpenSSH 参数 %s 的值为空", key)
			}
			if current.options[key] == "" {
				current.options[key] = value
			}
		}
	}
	if err = scanner.Err(); err != nil {
		return out, err
	}
	ids := map[string]string{}
	seen := map[string]bool{}
	var jumps []string
	for _, b := range blocks {
		for _, name := range b.names {
			lower := strings.ToLower(name)
			if !configToken(name) || seen[lower] {
				if name != "*" {
					out.Skipped++
				}
				continue
			}
			seen[lower] = true
			if len(seen) > 1024 {
				return out, diag.New(diag.OpenSSH, "单次最多导入 1024 条连接")
			}
			options := map[string]string{}
			for _, other := range blocks {
				if !slices.ContainsFunc(other.names, func(v string) bool { return v == "*" || strings.EqualFold(v, name) }) {
					continue
				}
				for k, v := range other.options {
					if options[k] == "" {
						options[k] = v
					}
				}
			}
			host, user := options["hostname"], options["user"]
			if host == "" {
				host = name
			}
			if user == "" {
				user = defaultUser
			}
			port := 22
			if options["port"] != "" {
				port, _ = strconv.Atoi(options["port"])
			}
			jump := strings.ToLower(options["proxyjump"])
			if jump == "none" {
				jump = ""
			}
			p, err := normalize(Profile{ID: rand.Text(), Name: name, User: user, Host: host, Port: port, Auth: "password", Encoding: "utf-8", Group: "OpenSSH"})
			if err != nil || !configToken(host) || !configToken(user) || options["proxycommand"] != "" {
				out.Skipped++
				continue
			}
			ids[lower] = p.ID
			out.Profiles = append(out.Profiles, p)
			jumps = append(jumps, jump)
		}
	}
	if len(out.Profiles) == 0 {
		return out, diag.New(diag.OpenSSH, "没有可导入的具体 Host 记录")
	}
	for i, jump := range jumps {
		if jump != "" {
			id := ids[jump]
			if id == "" {
				return ImportPlan{}, diag.Errorf(diag.Route, "连接 %s 的 ProxyJump 需引用同文件中的单个 Host 别名", out.Profiles[i].Name)
			}
			out.Profiles[i].JumpID = id
		}
	}
	rows := make([]saved, len(out.Profiles))
	for i := range rows {
		rows[i].Profile = out.Profiles[i]
	}
	if err := validateRoutes(rows); err != nil {
		return ImportPlan{}, err
	}
	return out, nil
}

func (s *Store) Import(plan ImportPlan) error {
	if len(plan.Profiles) == 0 || len(plan.Profiles) > 1024 {
		return diag.New(diag.OpenSSH, "无效的导入数量")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data
	d.Profiles = slices.Clone(d.Profiles)
	for _, p := range plan.Profiles {
		p.Auth, p.KeyPath, p.Remembered, p.LastUsed = "password", "", false, 0
		p, err := normalize(p)
		if err != nil {
			return err
		}
		for _, prior := range d.Profiles {
			if strings.EqualFold(p.Name, prior.Name) && p.Address() == prior.Address() && p.User == prior.User {
				return diag.Errorf(diag.OpenSSH, "连接 %s 已存在，未写入任何记录", p.Name)
			}
		}
		d.Profiles = append(d.Profiles, saved{Profile: p})
	}
	if err := validateRoutes(d.Profiles); err != nil {
		return err
	}
	if err := d.collectGroups(); err != nil {
		return err
	}
	return s.commit(d)
}

// Export never includes keys, key paths, credentials, known host pins,
// command history, group labels, or unrelated settings.
func ExportOpenSSH(list []Profile) (string, error) {
	var b strings.Builder
	names, used := map[string]string{}, map[string]bool{}
	for i, p := range list {
		if !configToken(p.Host) || !configToken(p.User) {
			return "", diag.New(diag.OpenSSH, "某个地址或用户名包含 OpenSSH 特殊字符，未导出")
		}
		name := p.Name
		if !configToken(name) || strings.ContainsAny(name, ":@") {
			name = fmt.Sprintf("hshell-%d", i+1)
		}
		for used[strings.ToLower(name)] {
			name += "-2"
		}
		used[strings.ToLower(name)] = true
		names[p.ID] = name
	}
	for _, p := range list {
		fmt.Fprintf(&b, "Host %s\n    HostName %s\n    User %s\n    Port %d\n    ForwardAgent no\n", names[p.ID], p.Host, p.User, p.Port)
		if p.JumpID != "" {
			jump := names[p.JumpID]
			if jump == "" {
				return "", diag.New(diag.Route, "缺少跳板机记录")
			}
			fmt.Fprintf(&b, "    ProxyJump %s\n", jump)
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}
