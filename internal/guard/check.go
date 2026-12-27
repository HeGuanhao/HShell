// Package guard recognises shell commands that remove the root directory or
// its immediate subdirectories. It never evaluates input or probes the server.
package guard

import (
	"path"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Never put command text or secrets into the prompt or diagnostic history.
type Risk string

const Root Risk = "操作可能删除根目录或根目录下的一级目录。"

// SystemTree is the independent hard boundary for recursive file management.
// A path may be off limits even when it does not need a confirmation dialog.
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

// RootOrChild is for directory targets only. A file name or extension never
// makes a path sensitive. Relative paths depend on the remote working directory.
func RootOrChild(p string) bool {
	return path.IsAbs(p) && path.Dir(path.Clean(p)) == "/"
}

// Check returns one decision for the entire submission, including nested
// commands. Unknown input and parser errors are not reasons to prompt.
func Check(s string) (risk Risk) {
	// All supported targets are absolute and all command names include
	// either 'r' (rm, rmdir) or 'f' (find).
	if !strings.Contains(s, "/") || !strings.ContainsAny(s, "rf") {
		return ""
	}
	defer func() {
		if recover() != nil {
			risk = ""
		}
	}()
	return inspect(strings.ReplaceAll(s, "\r", "\n"), 0)
}

func inspect(s string, depth int) (risk Risk) {
	if depth > 3 {
		return ""
	}
	parser := syntax.NewParser(syntax.Variant(syntax.LangBash))
	_ = parser.Stmts(strings.NewReader(s), func(stmt *syntax.Stmt) bool {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			if risk != "" {
				return false
			}
			if v, ok := n.(*syntax.CallExpr); ok {
				args := make([]string, len(v.Args))
				for i, w := range v.Args {
					args[i] = word(w)
				}
				risk = call(args, depth)
			}
			return risk == ""
		})
		return risk == ""
	})
	return risk
}

// Remove quoting for literal directory names. An expansion has no known
// local value, so it must not turn a relative operand into an absolute one.
const expansion = "\x00"

func word(w *syntax.Word) string {
	var out strings.Builder
	var join func([]syntax.WordPart)
	join = func(parts []syntax.WordPart) {
		for _, part := range parts {
			switch p := part.(type) {
			case *syntax.Lit:
				escaped := false
				for _, r := range p.Value {
					if r == '\\' && !escaped {
						escaped = true
						continue
					}
					out.WriteRune(r)
					escaped = false
				}
			case *syntax.SglQuoted:
				if p.Dollar && strings.Contains(p.Value, "\\") {
					out.WriteString(expansion)
				} else {
					out.WriteString(p.Value)
				}
			case *syntax.DblQuoted:
				join(p.Parts)
			default:
				out.WriteString(expansion)
			}
		}
	}
	join(w.Parts)
	return out.String()
}

// A flag such as -f alone permits deleting files, not directories. The
// terminal cannot stat a remote operand, so consider only directory-capable
// commands, an explicit trailing slash, and the root itself.
func removal(cmd string, args []string, roots []string) Risk {
	dirs, parents, options := cmd == "rmdir", false, true
	var paths []string
	for _, arg := range args {
		if options && strings.HasPrefix(arg, "-") {
			switch arg {
			case "--":
				options = false
			case "--help", "--version":
				return ""
			case "--recursive", "--dir":
				dirs = true
			case "--parents":
				parents = cmd == "rmdir"
			default:
				if !strings.HasPrefix(arg, "--") {
					dirs = dirs || strings.ContainsAny(arg, "rRd")
					parents = parents || cmd == "rmdir" && strings.Contains(arg, "p")
				}
			}
			continue
		}
		paths = append(paths, arg)
	}
	for _, arg := range paths {
		if arg == "{}" && dirs {
			for _, root := range roots {
				if rootTarget(root, parents) {
					return Root
				}
			}
		}
		if (dirs || strings.HasSuffix(arg, "/") || path.Clean(arg) == "/") && rootTarget(arg, parents) {
			return Root
		}
	}
	return ""
}

func rootTarget(p string, parents bool) bool {
	return !strings.Contains(p, expansion) && (RootOrChild(p) || parents && path.IsAbs(p))
}

func findRisk(args []string) Risk {
	var roots []string
	for len(args) > 0 {
		v := args[0]
		if v != "-P" && v != "-L" && v != "-H" && v != "--" {
			if strings.HasPrefix(v, "-") || v == "(" || v == "!" {
				break
			}
			roots = append(roots, v)
		}
		args = args[1:]
	}
	// File-only searches and deeper descendants cannot remove a top-level
	// directory. Do not apply these filters to an explicit -exec operand.
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-name", "-iname":
			// For a search starting at /work the only possible top-level
			// match is /work itself. A search from / can match any child.
			if i+1 < len(args) && !strings.Contains(args[i+1], expansion) {
				kept := roots[:0]
				for _, root := range roots {
					name, pattern := path.Base(root), args[i+1]
					if args[i] == "-iname" {
						name, pattern = strings.ToLower(name), strings.ToLower(pattern)
					}
					match, err := path.Match(pattern, name)
					if name == "/" || strings.ContainsAny(name, "*?[") || err != nil || match {
						kept = append(kept, root)
					}
				}
				roots = kept
			}
			i++
		case "-type":
			if i+1 < len(args) && !strings.Contains(args[i+1], "d") {
				roots = nil
			}
			i++
		case "-mindepth":
			if i+1 < len(args) {
				n, _ := strconv.Atoi(args[i+1])
				if n > 0 {
					kept := roots[:0]
					for _, root := range roots {
						if n == 1 && path.Clean(root) == "/" {
							kept = append(kept, root)
						}
					}
					roots = kept
				}
			}
			i++
		case "-delete":
			for _, root := range roots {
				if rootTarget(root, false) {
					return Root
				}
			}
		case "-exec", "-execdir", "-ok", "-okdir":
			start := i + 1
			for i++; i < len(args) && args[i] != ";" && args[i] != "+"; i++ {
			}
			if start < i {
				cmd := path.Base(args[start])
				if cmd == "rm" || cmd == "rmdir" {
					if risk := removal(cmd, args[start+1:i], roots); risk != "" {
						return risk
					}
				}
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
					return inspect(args[i+1], depth+1)
				}
			}
		case "eval":
			return inspect(strings.Join(args, " "), depth+1)
		case "find":
			return findRisk(args)
		case "rm", "rmdir":
			return removal(cmd, args, nil)
		}
		break
	}
	return ""
}
