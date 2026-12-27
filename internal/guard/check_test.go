package guard

import (
	"strings"
	"testing"
)

// These fixtures are parser input only. No interpreter is used.
func TestHighRisk(t *testing.T) {
	for _, s := range []string{
		"rm -rf /", "rm /", "sudo -- /usr/bin/rm --recursive -f --no-preserve-root /", "sudo -n -u root /bin/rm -fr //*",
		"command rm -R -- '/etc'", "rm /etc/../", "rm -fr /*", "rm -rf /apps", "rmdir /mydata",
		"rm -d /data", "rm --dir /app/", "rm -fR /var", "rm -ri /usr", "rmdir -p /projects/empty",
		"rm -rf /apps/child/..", "rm -rf /tmp/foo/../..", "rm -rf /a/b /opt /c/d", "rm -rf /中文目录/",
		"true && sudo rm -rf /*", "printf 'x';rm -r /boot", "echo $(rm -rf /data)",
		"echo nothing\r\nrm -rf /var", "r''m -rf /", "bash -lc 'rm -r /custom'",
		"sh -c \"rm -r /etc\"", "find / -delete", "find /foo -type d -delete", "find / -mindepth 1 -delete",
		"find /logs -name 'logs' -delete", "find /logs -iname 'LOGS' -delete", "find / -name 'temp' -delete",
		"find /data -exec rm -rf {} \\;", "find /data/logs -exec rm -r /top \\;",
		"echo abc | xargs -0 rm -rf /", "echo one | (sudo rm -rf /)", "if true; then rm -rf /; fi",
		"echo hello\nrm -r /first\nrm -r /second\n", "rm -r /foo\n# more", "rm -r /var/../usr/",
	} {
		if Check(s) != Root {
			t.Errorf("missed %q", s)
		}
	}
}

func TestDirectoryDepth(t *testing.T) {
	for _, p := range []string{"/", "///", "/name", "/dir/", "/dir/a/..", "/dir/..", "/一级目录"} {
		if !RootOrChild(p) {
			t.Errorf("missed %q", p)
		}
	}
	for _, p := range []string{"", ".", "..", "test", "my/dir", "~", "/var/log", "/data/repo/.git", "/home/me", "/etc/ssh"} {
		if RootOrChild(p) {
			t.Errorf("unexpected prompt for %q", p)
		}
	}
}

func TestLowRisk(t *testing.T) {
	if Check(strings.Repeat("a", 64<<10+1)) != "" {
		t.Fatal("length alone caused a prompt")
	}
	for _, s := range []string{
		"command rm -R -- '/etc/passwd'", "rm .ssh/authorized_keys", "rm -f ~/.ssh/id_rsa",
		"rm -rf \"$HOME\"", "rm -rf ${HOME}/.config", "rm -rf \"$target/\"",
		"rm -rf $target/*", "rm -- .env", "rm .bashrc",
		"/bin/rm /home/guest", "rm -rf ~/.", "rm -r .git",
		"sudo doas rm -rf /usr/lib", "env F=1 rm /etc/shadow", "\\rm /etc/hosts",
		"unlink /etc/sudoers", "echo $(rm /etc/passwd)", "echo nothing\r\nrm -rf /var/lib/mysql",
		"bash -lc 'rm -r /custom/*'", "sh -c \"rm -f /etc/shadow\"", "find / -type f -delete",
		"find /var/lib/mysql -delete", "find /data/logs -exec rm /etc/hosts \\;", "find /data -exec rm {} \\;",
		"truncate -s 0 /etc/passwd", "shred -u /etc/shadow", "mkfs.ext4 /dev/sda",
		"dd if=/dev/zero of=/dev/sda", "rm -f /dev/null", "echo a >/etc/hosts",
		">/etc/passwd", "sudo tee ~/.ssh/authorized_keys", "mv /etc/hosts backup",
		"if true; then rm -rf /project/cache; fi", "rm -rf /etc/'", "rm -f '/boot/config'",
		"rm -rf /etc/*", "rmdir /var/log", "rm /first.txt", "rm -f /README", "rm -- /top-file", "unlink /top-file",
		"rm --help -r /foo", "rm -rf /$dir", "rm -rf /data/$dir", "rm -rf /data/.git", "find /var -mindepth 1 -delete",
		"find / -mindepth 2 -delete", "find / -type f -exec rm -rf {} +", "find / -exec rm -rf /tmp/cache \\;",
		"find /tmp -name '*.log' -delete", "find /data -iname 'cache' -delete", "rm -r /$HOME",
		"echo one\npwd\nls /tmp\n", "echo one\t two\ncat /etc/profile\n", "rm -rf /app/sub/", "rm -rf /home/demo",
		"", "pwd", "ls /", "echo 'sudo rm -rf /'", "echo \"rm /etc/passwd\"", "echo rm -rf /",
		"printf '%s' 'rm -rf /etc'", "# rm -rf /", "date # rm -rf /", "cat /etc/shadow",
		"cat <<'EOF'\nrm -rf /\nEOF\n", "grep 'rm -rf /' log", "man rm", "sudo ls /etc", "rm -", "rm -- -test",
		"rm build.log", "sudo rm -rf ./build", "rm -r /tmp/测试", "rm -rf /home/demo/cache", "rm -f report-*.txt",
		"rm -rf /data/project", "rm -rf /data/project/*", "rm -rf /var/lib/app/cache/*", "rm -rf /usr/local/site/dist",
		"rm -rf ./build/*", "rm -r ./dist/assets", "rm -rf ../tmp", "rm -rf ./..", "rm -r *",
		"rm -f \"$file\"", "rm -rf \"$dest/cache\"", "rm -f /tmp/task-*.log", "find /tmp/build -type f -delete",
		"find . -type f -delete", "find ./build -exec rm {} \\;", "sh -c 'rm -rf ./dist/*'",
		"rm -f '*'", "rm -f \"*\"", "rm -f \\*", "grep foo /etc/hosts >/dev/null", "mv test /tmp",
		"cp ./source /tmp", "dd if=/dev/random of=file.bin", "find . -ls", "git rm /tmp/test.txt",
		"cat notes | grep 'rm'", "echo hi > ./log.txt", "bash -c 'echo rm /etc/passwd'",
	} {
		if reason := Check(s); reason != "" {
			t.Errorf("false alert for %q: %s", s, reason)
		}
	}
}

func TestPasteBoundaries(t *testing.T) {
	// The maximum clipboard size is 2 MiB. Long text alone must not prompt,
	// and many safe statements must not hide the final deletion.
	data := strings.Repeat("chapter /work/cache ", (2<<20)/20-2)
	if Check("cat <<'EOF'\n"+data+"\nEOF\n") != "" {
		t.Fatal("large document was treated as a command")
	}
	lines := strings.Repeat("echo 'rm -rf /'\r", 5000)
	if Check(lines) != "" || Check(lines+"rmdir /apps\r") != Root {
		t.Fatal("lost statement boundary in a long paste")
	}
}

func TestPending(t *testing.T) {
	var p Pending
	if p.Check("custom prompt >", "rm -rf /work\rpwd\r") != Root {
		t.Fatal("unrecognised prompt hid a deletion")
	}
	p.Add("echo ")
	if p.Check("", "rm -r /example\r") != "" || p.Check("echo", "rm -r /example\r") != "" {
		t.Fatal("partial echo turned an example into a command")
	}
	p.Clear()
	p.Add("rm -rf /work/cache")
	if p.Check("rm -rf /", "") != "" || p.Check("rm -rf /work", "") != "" || p.Check("rmdir /", "") != Root {
		t.Fatal("partial echo")
	}
	p.Clear()
	for _, line := range []string{"rm -f /README", "rm -rf /tmp/logs", "rm /etc/hosts", "rm ~/.ssh/id_rsa", "rm -rf /$dir", "ls /", "echo 'rm -rf /'", "mkdir /data", "rm -rf /工作/项目"} {
		p.Add(line)
		if p.Check("", "") != "" {
			t.Errorf("unexpected prompt before echo for %q", line)
		}
		p.Clear()
	}
	for _, line := range []string{"sudo rm -rf /", "rm -rf /etc", "rmdir /project", "rm -rf /*", "pwd;rm -rf /work", "rm -rf /DATA", "rm -ri /top"} {
		for _, r := range line {
			p.Add(string(r))
		}
		if p.Check("", "") == "" {
			t.Error(line)
		}
		p.Clear()
	}
	p.Add("rm -rf ")
	if p.Check("", "/") == "" || p.Check("", "./build") != "" {
		t.Fatal("split command")
	}
	p.Add("/*")
	p.Backspace()
	p.Backspace()
	p.Add("build")
	if p.Check("", "") != "" {
		t.Fatal("backspace")
	}
	p.Add("\x03token-privateXYZ")
	if strings.Contains(string(p.line), "token") || strings.Contains(string(p.line), "private") {
		t.Fatal("literal stored")
	}
	p.Add("\x15")
	if len(p.line) > 0 {
		t.Fatal("line not cleared")
	}
	p.Add(strings.Repeat("a ", 10000))
	if len(p.line) > 4096 || p.Check("", "") != "" {
		t.Fatal("bounds")
	}
	p.Add("\r")
	if p.Check("", "") != "" {
		t.Fatal("line not reset")
	}
}

func FuzzGuard(f *testing.F) {
	for _, line := range []string{"rm -rf /", "date # rm -f /", "echo $(rm /etc/passwd)", "sudo -u", "rm -rf \"$dir\"", "rm -rf /tmp/a\x7f\x03"} {
		f.Add(line)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var p Pending
		p.Add(s)
		p.Backspace()
		p.Add("a")
		_ = p.Check("", "")
		_ = Check(s)
	})
}
