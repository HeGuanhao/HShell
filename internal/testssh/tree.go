package testssh

import (
	"bufio"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	TreeConfirm int32 = 1 + iota
	TreeOtherNamespace
	TreeRefuse
	TreeLoseReply
	TreePartial
	TreeFalseSuccess
	TreeUnsupported
	TreeRecentEdit
	TreeConfirmEdits
)

// A protocol double, never a shell or a Python interpreter. The only paths
// touched are a challenge and a known fixture in the in-memory SFTP server.
func (s *Server) treeFixture(ch ssh.Channel, mode int32, command string) {
	defer ch.Close()
	s.TreeRequests.Add(1)
	reader := bufio.NewReader(ch)
	line, err := reader.ReadBytes('\n')
	var request []json.RawMessage
	var target, marker string
	if err != nil || json.Unmarshal(line, &request) != nil || len(request) != 6 ||
		json.Unmarshal(request[0], &target) != nil || json.Unmarshal(request[1], &marker) != nil ||
		strings.Contains(command, target) || !strings.HasPrefix(marker, ".hshell-check-") ||
		strings.Contains(marker, "/") || !strings.HasSuffix(marker, ".part") {
		return
	}
	if mode == TreeUnsupported {
		fmt.Fprintln(ch, "UNSUPPORTED")
		return
	}
	if mode == TreeRefuse {
		fmt.Fprintln(ch, "REFUSED")
		return
	}
	name := path.Join(target, marker)
	const token = "1234567890abcdef1234567890abcdef1234567890abcdef"
	if mode != TreeOtherNamespace {
		r := sftp.NewRequest("Put", name)
		r.Flags = 2 | 8 | 32
		file, err := s.fs.FilePut.Filewrite(r)
		if err != nil {
			return
		}
		if _, err = file.WriteAt([]byte(token), 0); err != nil {
			return
		}
	}
	fmt.Fprintln(ch, "READY")
	reply, err := reader.ReadString('\n')
	if mode != TreeOtherNamespace {
		_ = s.fs.FileCmd.Filecmd(sftp.NewRequest("Remove", name))
	}
	if err != nil || reply != "DELETE "+token+"\n" {
		return
	}
	if mode == TreeRecentEdit {
		fmt.Fprintln(ch, "RECENT_EDIT")
		return
	}
	if mode == TreeConfirmEdits {
		fmt.Fprintln(ch, "CONFIRM_EDITS")
		reply, err = reader.ReadString('\n')
		if err != nil || reply != "INCLUDE_EDITS "+token+"\n" {
			return
		}
	}
	s.TreeCommits.Add(1)
	switch mode {
	case TreeLoseReply:
		return
	case TreePartial:
		fmt.Fprintln(ch, "PARTIAL")
		return
	case TreeConfirm, TreeConfirmEdits:
		_ = s.fs.FileCmd.Filecmd(sftp.NewRequest("Remove", path.Join(target, "child.txt")))
		if err = s.fs.FileCmd.Filecmd(sftp.NewRequest("Rmdir", target)); err != nil {
			fmt.Fprintln(ch, "PARTIAL")
			return
		}
	}
	fmt.Fprintln(ch, "REMOVED")
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{0}))
}
