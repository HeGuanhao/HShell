package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/pkg/sftp"
	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	MaxTextSize = 256 << 10
	previewSize = 64 << 10
	hexSize     = 4096
)

type Document struct {
	Entry     Entry
	Text      string
	Encoding  string
	ReadOnly  string
	BOM, CRLF bool
	digest    [sha256.Size]byte
}

func (d Document) Format() string {
	if d.Encoding == "HEX" {
		return "十六进制"
	}
	codec := d.Encoding
	if d.BOM {
		codec += " BOM"
	}
	if d.CRLF {
		return codec + " · CRLF"
	}
	return codec + " · LF"
}

func decodeDocument(e Entry, b []byte, codec string) (Document, error) {
	d := Document{Entry: e, digest: sha256.Sum256(b)}
	if codec != "" && codec != "UTF-8" && codec != "GB18030" && codec != "HEX" {
		return Document{}, diag.New(diag.TextEncoding, "不支持的文本编码")
	}
	truncated := int64(len(b)) < e.Size
	binaryView := func() Document {
		d.Encoding = "HEX"
		d.ReadOnly = "二进制预览，只读"
		if e.Size > hexSize {
			d.ReadOnly = "仅预览前 4 KiB，只读"
		}
		d.Text = hex.Dump(b[:min(len(b), hexSize)])
		return d
	}
	if codec == "HEX" || bytes.IndexByte(b, 0) >= 0 {
		return binaryView(), nil
	}
	if truncated {
		d.ReadOnly = "文件超过 256 KiB，仅预览前 64 KiB"
	}
	if bytes.HasPrefix(b, []byte{0xef, 0xbb, 0xbf}) {
		b = b[3:]
		d.BOM = true
		codec = "UTF-8"
	}
	// A prefix may end inside a multi-byte character. Only discard an
	// incomplete suffix in a read-only preview.
	cut := 0
	if truncated {
		cut = min(3, len(b))
	}
	ok := false
	if codec != "GB18030" {
		for n := 0; n <= cut; n++ {
			if prefix := b[:len(b)-n]; utf8.Valid(prefix) {
				d.Text = string(prefix)
				d.Encoding = "UTF-8"
				ok = true
				break
			}
		}
	}
	if !ok && codec != "UTF-8" {
		for n := 0; n <= cut; n++ {
			prefix := b[:len(b)-n]
			s, err := simplifiedchinese.GB18030.NewDecoder().Bytes(prefix)
			if err != nil {
				continue
			}
			roundTrip, err := simplifiedchinese.GB18030.NewEncoder().Bytes(s)
			if err == nil && bytes.Equal(roundTrip, prefix) {
				d.Encoding = "GB18030"
				d.Text = string(s)
				ok = true
				break
			}
		}
	}
	if !ok && codec != "" {
		return Document{}, diag.New(diag.TextEncoding, "内容与所选编码不符，请换一种打开方式")
	}
	if !ok || strings.IndexFunc(d.Text, func(r rune) bool { return r < 32 && r != '\n' && r != '\r' && r != '\t' }) >= 0 {
		return binaryView(), nil
	}
	if strings.Contains(d.Text, "\r") {
		d.CRLF = true
		rest := strings.ReplaceAll(d.Text, "\r\n", "")
		if strings.ContainsAny(rest, "\r\n") {
			d.ReadOnly = "混合或非标准换行，仅供预览"
		}
		d.Text = strings.ReplaceAll(d.Text, "\r\n", "\n")
	}
	return d, nil
}

// Text uses LF in memory. Only the Windows multiline edit control needs CRLF.
func (d Document) Encode(text string) ([]byte, error) {
	if d.ReadOnly != "" || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return nil, diag.New(diag.Document, "无法保存只读或无效文本")
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.ContainsRune(text, '\r') {
		return nil, diag.New(diag.TextEncoding, "发现异常换行，未保存")
	}
	if d.CRLF {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	var b []byte
	switch d.Encoding {
	case "GB18030":
		var err error
		b, err = simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(text))
		if err != nil {
			return nil, diag.New(diag.TextEncoding, "文本无法转为 GB18030，未保存")
		}
	case "UTF-8":
		if d.BOM {
			text = "\ufeff" + text
		}
		b = []byte(text)
	default:
		return nil, diag.New(diag.Document, "无法保存二进制预览")
	}
	if len(b) > MaxTextSize {
		return nil, diag.New(diag.Document, "内容超过 256 KiB，请另存到本地")
	}
	return b, nil
}

func readPrefix(ctx context.Context, c *sftp.Client, p string, n, expectedSize int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := c.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || n < 0 || n > MaxTextSize || info.Size() < n || info.Size() != expectedSize {
		return nil, diag.New(diag.Stale, "文件类型或大小已变化")
	}
	b := make([]byte, int(n))
	_, err = io.ReadFull(f, b)
	if err != nil {
		return nil, err
	}
	if n == expectedSize {
		after, err := f.Stat()
		if err != nil || after.Size() != expectedSize || !after.ModTime().Equal(info.ModTime()) {
			return nil, diag.New(diag.Stale, "远程文件在读取时已变化，请刷新后再试")
		}
	}
	return b, ctx.Err()
}

func (m *Manager) ReadDocument(id, dir string, e Entry, codec string) (Document, error) {
	if !e.RegularFile(dir) || e.Size < 0 {
		return Document{}, diag.New(diag.Document, "只能预览普通文件")
	}
	return fileOp(m, id, func(ctx context.Context, c *sftp.Client) (Document, error) {
		if _, err := verifyEntry(ctx, c, dir, e); err != nil {
			return Document{}, err
		}
		n := e.Size
		if codec == "HEX" {
			n = min(n, hexSize)
		} else if n > MaxTextSize {
			n = previewSize
		}
		b, err := readPrefix(ctx, c, path.Join(dir, e.Name), n, e.Size)
		if err != nil {
			return Document{}, err
		}
		return decodeDocument(e, b, codec)
	})
}

func (m *Manager) SaveDocument(id, dir string, d Document, text string) error {
	if !d.Entry.RegularFile(dir) || d.Entry.Size < 0 || d.Entry.Size > MaxTextSize {
		return diag.New(diag.Document, "不支持保存此文件")
	}
	data, err := d.Encode(text)
	if err != nil {
		return err
	}
	return m.change(id, dir, d.Entry, func(ctx context.Context, c *sftp.Client, target string) error {
		if _, ok := c.HasExtension("posix-rename@openssh.com"); !ok {
			return diag.New(diag.Document, "服务器不支持原子替换，原文件已保留，请另存到本地")
		}
		orig, err := verifyEntry(ctx, c, dir, d.Entry)
		if err != nil {
			return err
		}
		if orig.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return diag.New(diag.Permissions, "带特殊权限的文件仅支持预览")
		}
		tmp := path.Join(dir, ".hshell-edit-"+rand.Text()+".part")
		f, err := c.OpenFileMode(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return diag.Errorf(diag.Permissions, "无法在此目录创建临时文件: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = c.RemoveFileOnly(tmp)
			}
		}()
		// Write a private sibling. Only replace the original after every check
		// succeeds; do not fall back to truncating or deleting it first.
		if err = f.Chmod(0600); err == nil {
			private, statErr := f.Stat()
			if statErr != nil || !private.Mode().IsRegular() || private.Mode().Perm() != 0600 {
				err = diag.New(diag.Permissions, "无法保证临时文件权限，原文件已保留")
			}
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			var count int
			count, err = f.Write(data)
			if err == nil && count != len(data) {
				err = io.ErrShortWrite
			}
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		temp, err := c.Lstat(tmp)
		if err != nil || !temp.Mode().IsRegular() || temp.Size() != int64(len(data)) {
			return diag.New(diag.Checksum, "临时文件写入不完整，原文件已保留")
		}
		written, readErr := readPrefix(ctx, c, tmp, int64(len(data)), int64(len(data)))
		if readErr != nil || !bytes.Equal(written, data) {
			return diag.New(diag.Checksum, "临时文件回读校验失败，原文件已保留")
		}
		if fileEntry(temp).Owner != d.Entry.Owner {
			stat, ok := orig.Sys().(*sftp.FileStat)
			if !ok || c.Chown(tmp, int(stat.UID), int(stat.GID)) != nil {
				return diag.New(diag.Permissions, "无法保留原属主，请另存到本地")
			}
		}
		if err = c.Chmod(tmp, orig.Mode().Perm()); err != nil {
			return err
		}
		temp, err = c.Lstat(tmp)
		if err != nil || !temp.Mode().IsRegular() || temp.Mode().Perm() != orig.Mode().Perm() || fileEntry(temp).Owner != d.Entry.Owner {
			return diag.New(diag.Permissions, "无法保留文件权限或属主，请另存到本地")
		}
		if _, err = verifyEntry(ctx, c, dir, d.Entry); err != nil {
			return err
		}
		current, err := readPrefix(ctx, c, target, d.Entry.Size, d.Entry.Size)
		if err != nil {
			return err
		}
		if sha256.Sum256(current) != d.digest {
			return diag.New(diag.Stale, "远程内容已被修改，未覆盖，请将当前编辑另存到本地")
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = c.PosixRename(tmp, target); err != nil {
			return diag.Errorf(diag.UnknownResult, "服务器未确认替换，请刷新后核对: %w", err)
		}
		committed = true
		return nil
	})
}
