// Package guard recognises common destructive shell operations. It never
// evaluates a command, expands an environment variable or opens a file.
package guard

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Reasons are fixed strings. Do not put the command, tokens or secrets in
// alerts, logs, notifications or diagnostic history.
type Risk string

const (
	Root      Risk = "操作可能删除根目录、根目录下的一级路径或其全部内容。"
	Protected Risk = "操作可能删除或覆盖系统文件、用户主目录、密钥或重要配置。"
	Dynamic   Risk = "变量或子命令为空时，删除范围可能扩展到根目录。"
	Disk      Risk = "操作可能直接覆盖磁盘或破坏文件系统。"
	Complex   Risk = "内容过长或过于复杂，无法可靠判断执行范围。"
)

// SystemTree is a hard boundary for the file manager's recursive action.
// Commands targeting these paths are always subject to confirmation.
func SystemTree(p string) bool {
	p = path.Clean(p)
	switch p {
	case "/", "~", "/root", "/home", "/Users", "/var", "/opt", "/srv", "/tmp", "/mnt", "/media", "/run", "/sys", "/proc", "/dev", "/lost+found",
		"/etc", "/boot", "/bin", "/sbin", "/lib", "/lib64", "/usr", "/usr/lib", "/usr/lib64", "/usr/bin", "/usr/sbin", "/usr/local", "/var/lib", "/System", "/Windows":
		return true
	}
	for _, prefix := range []string{"/boot", "/bin", "/sbin", "/lib", "/lib64", "/usr/bin", "/usr/sbin", "/usr/lib", "/usr/lib64", "/System", "/Windows", "/dev", "/proc", "/sys", "/run"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	if parent := path.Dir(p); parent == "/home" || parent == "/Users" {
		return true
	}
	if strings.HasPrefix(p, "/etc/") || path.Base(p) == ".config" {
		return true
	}
	switch p {
	case "/var/lib/mysql", "/var/lib/postgresql", "/var/lib/docker", "/var/lib/redis", "/var/lib/kubelet":
		return true
	}
	for part := range strings.SplitSeq(p, "/") {
		switch part {
		case ".ssh", ".gnupg", ".aws", ".kube":
			return true
		}
	}
	return false
}

// Sensitive is shared by the terminal and file manager. Judge the target,
// not the presence of -r, a wildcard or a directory with many descendants.
func Sensitive(p string) bool {
	p = path.Clean(p)
	if SystemTree(p) || path.Dir(p) == "/" || p == "/var/log" {
		return true
	}
	for part := range strings.SplitSeq(p, "/") {
		switch part {
		case ".git", ".config":
			return true
		}
	}
	name := path.Base(p)
	switch name {
	case ".env", ".profile", ".bashrc", ".zshrc", ".bash_profile", "authorized_keys", "id_rsa", "id_ed25519", "id_ecdsa", "known_hosts":
		return true
	}
	return strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key")
}

// Check examines complete statements and nested expansions, including
// pipelines and substitutions. A parse failure is not a safety guarantee.
func Check(s string) (risk Risk) {
	if len(s) > 64<<10 {
		return Complex
	}
	if strings.TrimSpace(s) == "" {
		return ""
	}
	defer func() {
		if recover() != nil {
			risk = Complex
		}
	}()
	return inspect(strings.ReplaceAll(s, "\r", "\n"), 0)
}

func inspect(s string, depth int) (risk Risk) {
	if depth > 3 {
		return Complex
	}
	parser := syntax.NewParser(syntax.Variant(syntax.LangBash))
	err := parser.Stmts(strings.NewReader(s), func(stmt *syntax.Stmt) bool {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			if risk != "" {
				return false
			}
			switch v := n.(type) {
			case *syntax.CallExpr:
				args := make([]string, len(v.Args))
				for i, w := range v.Args {
					args[i] = word(w)
				}
				risk = call(args, depth)
			case *syntax.Redirect:
				switch v.Op {
				case syntax.RdrOut, syntax.RdrClob, syntax.RdrAll, syntax.DplOut:
					if v.Word != nil {
						risk = target(word(v.Word), false)
					}
				}
			}
			return risk == ""
		})
		return risk == ""
	})
	if err != nil && risk == "" {
		for _, marker := range []string{"rm ", "unlink ", "shred ", "-delete", "mkfs", "of=/dev/"} {
			if strings.Contains(s, marker) {
				return Complex
			}
		}
	}
	return risk
}

// Build a non-executable token. Preserve shell metacharacters only when
// unquoted. The marker represents an expansion with no known local value.
const expansion = "\x00"

// A quoted glob is literal unless explicitly passed to another shell.
var quoteGlob = strings.NewReplacer("*", "\x01", "?", "\x02", "[", "\x03")
var unquoteGlob = strings.NewReplacer("\x01", "*", "\x02", "?", "\x03", "[")

func word(w *syntax.Word) string {
	var out strings.Builder
	var join func([]syntax.WordPart, bool)
	join = func(parts []syntax.WordPart, quoted bool) {
		for _, part := range parts {
			switch p := part.(type) {
			case *syntax.Lit:
				escaped := false
				for _, r := range p.Value {
					if r == '\\' && !escaped {
						escaped = true
						continue
					}
					if (escaped || quoted) && strings.ContainsRune("*?[", r) {
						out.WriteString(quoteGlob.Replace(string(r)))
					} else {
						out.WriteRune(r)
					}
					escaped = false
				}
			case *syntax.SglQuoted:
				if p.Dollar && strings.Contains(p.Value, "\\") {
					out.WriteString(expansion)
				} else {
					out.WriteString(quoteGlob.Replace(p.Value))
				}
			case *syntax.DblQuoted:
				join(p.Parts, true)
			case *syntax.ParamExp:
				if p.Param != nil && p.Param.Value == "HOME" && p.Exp == nil {
					out.WriteByte('~')
				} else {
					out.WriteString(expansion)
				}
			default:
				out.WriteString(expansion)
			}
		}
	}
	join(w.Parts, false)
	return out.String()
}

func target(arg string, deleting bool) Risk {
	if arg == "" {
		return ""
	}
	p := path.Clean(arg)
	if !deleting && (p == "/dev/null" || p == "/dev/stdout" || p == "/dev/stderr") {
		return ""
	}
	if strings.HasPrefix(p, "/dev/") {
		return Disk
	}
	if p == "/" || deleting && path.Dir(p) == "/" {
		return Root
	}
	if deleting && strings.Contains(arg, expansion) {
		// A variable is not a reason to warn on every file. Only flag an
		// expansion that could collapse to the root or a root-wide glob.
		empty := path.Clean(strings.ReplaceAll(arg, expansion, ""))
		if empty == "/" || path.Dir(empty) == "/" && strings.ContainsAny(empty, "*?[") {
			return Dynamic
		}
	}
	if Sensitive(p) && (deleting || path.Dir(p) != "/" || SystemTree(p)) {
		return Protected
	}
	if deleting && (path.Base(p) == "*" || path.Base(p) == ".*" || path.Base(p) == "**") && Sensitive(path.Dir(p)) {
		return Protected
	}
	return ""
}

func findRisk(args []string) Risk {
	var roots []string
	inExpr := false
	for i, v := range args {
		if !inExpr {
			switch v {
			case "-P", "-L", "-H", "--":
				continue
			}
			if !strings.HasPrefix(v, "-") && v != "(" && v != "!" {
				roots = append(roots, v)
				continue
			}
			inExpr = true
		}
		switch v {
		case "-delete":
		case "-exec", "-execdir", "-ok", "-okdir":
			if i+1 >= len(args) {
				continue
			}
			switch path.Base(args[i+1]) {
			case "rm", "unlink", "shred", "rmdir":
				for _, dest := range args[i+2:] {
					if dest == ";" || dest == "+" {
						break
					}
					if risk := target(dest, true); risk != "" {
						return risk
					}
				}
			default:
				continue
			}
		default:
			continue
		}
		for _, root := range roots {
			if risk := target(root, true); risk != "" {
				return risk
			}
		}
	}
	return ""
}

func call(args []string, depth int) Risk {
	for len(args) > 0 {
		cmd := path.Base(args[0])
		args = args[1:]
		switch cmd {
		case "sudo", "doas", "env", "command", "exec", "nohup", "busybox", "xargs", "time", "nice":
			for len(args) > 0 {
				opt := args[0]
				if opt == "--" {
					args = args[1:]
					break
				}
				if !strings.HasPrefix(opt, "-") && !strings.Contains(opt, "=") {
					break
				}
				args = args[1:]
				switch opt {
				case "-u", "-g", "-h", "-p", "-C", "-D", "-t", "-n", "-I", "-P", "--user", "--group", "--chdir", "--unset", "--max-args", "--max-procs":
					if len(args) > 0 && !(opt == "-n" && (cmd == "sudo" || cmd == "doas")) {
						args = args[1:]
					}
				}
			}
			continue
		case "sh", "bash", "dash", "zsh", "ksh", "ash":
			for i, arg := range args {
				if !strings.HasPrefix(arg, "-") {
					break
				}
				if (arg == "--command" || !strings.HasPrefix(arg, "--") && strings.Contains(arg, "c")) && i+1 < len(args) {
					return inspect(unquoteGlob.Replace(args[i+1]), depth+1)
				}
			}
		case "eval":
			return inspect(unquoteGlob.Replace(strings.Join(args, " ")), depth+1)
		case "find":
			return findRisk(args)
		case "rm", "unlink", "rmdir", "shred", "truncate", "mv", "cp", "tee":
			deleting := cmd != "tee" && cmd != "cp"
			options := true
			for i, v := range args {
				if options && strings.HasPrefix(v, "-") {
					if v == "--" {
						options = false
					}
					continue
				}
				if cmd == "cp" && i != len(args)-1 {
					continue
				}
				if (cmd == "cp" || cmd == "mv") && i == len(args)-1 && (v == "/tmp" || v == "~" || v == "/" || v == "/home" || v == "/root") {
					continue
				}
				if risk := target(v, deleting); risk != "" {
					return risk
				}
			}
		case "dd":
			for _, v := range args {
				if p, ok := strings.CutPrefix(v, "of="); ok {
					return target(p, false)
				}
			}
		case "wipefs", "blkdiscard", "mkswap", "mkfs":
			for _, v := range args {
				if !strings.HasPrefix(v, "-") {
					return Disk
				}
			}
		default:
			if strings.HasPrefix(cmd, "mkfs.") && len(args) > 0 {
				return Disk
			}
		}
		break
	}
	return ""
}
