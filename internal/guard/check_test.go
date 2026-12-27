package guard

import (
	"strings"
	"testing"
)

// These fixtures are parser input only. No interpreter is used.
func TestHighRisk(t *testing.T) {
	for _, s := range []string{
		"rm -rf /", "sudo -- /usr/bin/rm --recursive -f --no-preserve-root /", "sudo -n -u root /bin/rm -fr //*",
		"command rm -R -- '/etc/passwd'", "rm /etc/../", "rm -fr /*", "rm -rf /apps", "rmdir /mydata",
		"rm .ssh/authorized_keys", "rm -f ~/.ssh/id_rsa", "rm -rf \"$HOME\"", "rm -rf ${HOME}/.config",
		"rm -rf \"$target/\"", "rm -rf $target/*", "rm -- .env", "rm .bashrc", "/bin/rm /home/guest",
		"rm -rf ~/.", "rm -r .git", "sudo doas rm -rf /usr/lib", "env F=1 rm /etc/shadow", "\\rm /etc/hosts",
		"unlink /etc/sudoers", "true && sudo rm -rf /*", "printf 'x';rm -r /boot",
		"echo $(rm /etc/passwd)", "echo nothing\r\nrm -rf /var/lib/mysql", "r''m -rf /",
		"bash -lc 'rm -r /custom/*'", "sh -c \"rm -f /etc/shadow\"", "find / -type f -delete",
		"find /var/lib/mysql -delete", "find /data/logs -exec rm /etc/hosts \\;", "rm -rf /tmp/foo/../..",
		"find /data -exec rm {} \\;", "echo abc | xargs -0 rm -rf /", "truncate -s 0 /etc/passwd",
		"shred -u /etc/shadow", "mkfs.ext4 /dev/sda", "dd if=/dev/zero of=/dev/sda", "rm -f /dev/null",
		"echo a >/etc/hosts", ">/etc/passwd", "sudo tee ~/.ssh/authorized_keys", "mv /etc/hosts backup",
		"echo one | (sudo rm -rf /)", "if true; then rm -rf /; fi", "rm -rf /etc/'", "rm -f '/boot/config'",
	} {
		if Check(s) == "" {
			t.Errorf("missed %q", s)
		}
	}
	if Check(strings.Repeat("a", 64<<10+1)) != Complex {
		t.Fatal("unbounded syntax analysis")
	}
}
func TestLowRisk(t *testing.T) {
	for _, s := range []string{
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

func TestPending(t *testing.T) {
	var p Pending
	for _, line := range []string{"sudo rm -rf /", "rm -f /etc/hosts", "rm -rf \"$HOME\"", "rm -rf /*", "pwd;rm -rf ~/.ssh", "rm -rf /DATA"} {
		for _, r := range line {
			p.Add(string(r))
		}
		if p.Check("") == "" {
			t.Error(line)
		}
		p.Clear()
	}
	p.Add("rm -rf ")
	if p.Check("/") == "" || p.Check("./build") != "" {
		t.Fatal("split command")
	}
	p.Add("/*")
	p.Backspace()
	p.Backspace()
	p.Add("build")
	if p.Check("") != "" {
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
	if len(p.line) > 4096 || p.Check("") != Complex {
		t.Fatal("bounds")
	}
	p.Add("\r")
	if p.Check("") != "" {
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
		_ = p.Check("")
		_ = Check(s)
	})
}
