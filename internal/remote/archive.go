package remote

import (
	"archive/zip"
	"compress/flate"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/pkg/sftp"
)

// Zip a single remote file or folder while reading it over SFTP. No shell,
// remote scratch archive or uncompressed local mirror is needed.
func (m *Manager) Archive(id, dir string, e Entry, local string) error {
	if !e.SafeTarget(dir) || !filepath.IsAbs(local) {
		return diag.New(diag.FilePath, "请选择普通文件或文件夹，以及本地 ZIP 路径")
	}
	return m.enqueue(id, Transfer{Direction: "archive", Name: e.Name + ".zip", Remote: path.Join(dir, e.Name), Local: local, source: e})
}

type zipTransfer struct {
	j                         *job
	client                    *sftp.Client
	zw                        *zip.Writer
	seen                      map[string]bool
	count, skipped, pathBytes int
	buf                       []byte
}

func (j *job) archive(c *sftp.Client) error {
	if _, err := verifyEntry(j.ctx, c, path.Dir(j.Remote), j.source); err != nil {
		return err
	}
	dest, err := os.CreateTemp(filepath.Dir(j.Local), ".hshell-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(dest.Name())
	defer dest.Close()
	z := &zipTransfer{j: j, client: c, zw: zip.NewWriter(dest), seen: make(map[string]bool), buf: make([]byte, 32<<10)}
	var compressor *flate.Writer
	z.zw.RegisterCompressor(zip.Deflate, func(dst io.Writer) (io.WriteCloser, error) {
		if compressor != nil {
			compressor.Reset(dst)
			return compressor, nil
		}
		var err error
		compressor, err = flate.NewWriter(dst, flate.BestSpeed)
		return compressor, err
	})
	if err = z.add(j.Remote, j.source.Name, 0); err != nil {
		return err
	}
	if err = z.zw.Close(); err != nil {
		return err
	}
	if err = dest.Sync(); err != nil {
		return err
	}
	if err = dest.Close(); err != nil {
		return err
	}
	if err = j.ctx.Err(); err != nil {
		return err
	}
	j.Total = j.Completed
	if z.skipped > 0 {
		j.Message = fmt.Sprintf("已跳过 %d 个链接或特殊文件", z.skipped)
	}
	return installNew(dest.Name(), j.Local)
}

func archiveNameOK(s string) bool {
	return (Entry{Name: s, Kind: "file"}).SafeTarget("/") && !strings.ContainsAny(s, "\\:*?\"<>|\r\n") && filepath.IsLocal(s) && strings.TrimRight(s, ". ") == s
}

func (z *zipTransfer) add(remote, rel string, depth int) error {
	ctx := z.j.ctx
	if err := ctx.Err(); err != nil {
		return err
	}
	z.count++
	z.pathBytes += len(rel)
	if depth > 48 || z.count > 10000 || z.pathBytes > 4<<20 || len(rel) > 4096 {
		return diag.New(diag.Archive, "文件夹过大或层级过深，请分批打包")
	}
	key := strings.ToLower(rel)
	if !archiveNameOK(path.Base(rel)) || z.seen[key] {
		return diag.New(diag.Archive, "有文件名无法在 Windows 中安全解压，或名称仅大小写不同")
	}
	z.seen[key] = true
	info, err := z.client.Lstat(remote)
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		z.skipped++
		return nil
	}
	if err = verifyCanonicalPath(ctx, z.client, remote); err != nil {
		return diag.New(diag.Stale, "打包路径已变化，已停止")
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	header.Name = rel
	if info.IsDir() {
		header.Name += "/"
		if _, err = z.zw.CreateHeader(header); err != nil {
			return err
		}
		children, err := z.client.ReadDirContext(ctx, remote)
		if err != nil {
			return err
		}
		for _, child := range children {
			if !validName(child.Name()) {
				return diag.New(diag.FilePath, "无效的远程文件名")
			}
			if !child.IsDir() && !child.Mode().IsRegular() {
				z.skipped++
				continue
			}
			if err = z.add(path.Join(remote, child.Name()), rel+"/"+child.Name(), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	f, err := z.client.Open(remote)
	if err != nil {
		return err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || actual.Size() < 0 || actual.Size() != info.Size() {
		return diag.New(diag.Stale, "打包时源文件已改变")
	}
	header.Method = zip.Deflate
	w, err := z.zw.CreateHeader(header)
	if err != nil {
		return err
	}
	dst := archiveSink{ctx, w, z.j}
	n, err := io.CopyBuffer(dst, io.LimitReader(f, actual.Size()), z.buf)
	if err != nil {
		return err
	}
	if n != actual.Size() {
		return diag.New(diag.Archive, "打包时文件读取不完整")
	}
	after, err := f.Stat()
	if err != nil || after.Size() != actual.Size() || !after.ModTime().Equal(actual.ModTime()) {
		return diag.New(diag.Stale, "打包时文件已变化，请重试")
	}
	return ctx.Err()
}

type archiveSink struct {
	ctx context.Context
	w   io.Writer
	j   *job
}

func (dst archiveSink) Write(p []byte) (int, error) {
	if err := dst.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := dst.w.Write(p)
	dst.j.progress(n)
	return n, err
}
