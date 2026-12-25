package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

var (
	ErrNetwork = errors.New("无法连接 GitHub，请检查网络后重试")
	ErrDisk    = errors.New("无法写入程序目录，请将 HShell 放在可写的文件夹")
	ErrBusy    = errors.New("程序文件正被占用，已保留当前版本")
)

const (
	releaseURL = "https://github.com/" + Project + "/releases/"
	apiURL     = "https://api.github.com/repos/" + Project + "/releases/"
)

type opener func(context.Context, string) (io.ReadCloser, error)
type Progress func(received, total int64)

// Latest fetches signed metadata only. It cannot create a staging file,
// download an executable, interrupt a session or install an update.
func Latest(ctx context.Context, current string) (*Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	return discover(ctx, current, releaseKey(), openHTTPS)
}

// Download stages only the signed release explicitly approved in About.
// It never looks up "latest": a newer publication needs its own consent.
func Download(ctx context.Context, current string, approved Manifest, progress Progress) (*Pending, error) {
	target, err := os.Executable()
	if err != nil {
		return nil, ErrDisk
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	return download(ctx, current, target, approved, releaseKey(), openHTTPS, progress)
}

func readSmall(ctx context.Context, openURL opener, url string, n int64) ([]byte, error) {
	r, err := openURL(ctx, url)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, n+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > n {
		return nil, ErrIntegrity
	}
	return b, ctx.Err()
}

// Some networks block github.com downloads but allow the public API asset
// endpoint. Use only numeric asset IDs from this repository, never remote URLs.
func apiAsset(ctx context.Context, openURL opener, release, asset string) (io.ReadCloser, error) {
	b, err := readSmall(ctx, openURL, apiURL+release, 256<<10)
	if err != nil {
		return nil, err
	}
	var info struct {
		Assets []struct {
			Name string
			ID   int64
		}
	}
	if json.Unmarshal(b, &info) != nil {
		return nil, ErrNetwork
	}
	for _, a := range info.Assets {
		if a.Name == asset && a.ID > 0 {
			return openURL(ctx, fmt.Sprintf("%sassets/%d", apiURL, a.ID))
		}
	}
	return nil, ErrNetwork
}

func openAsset(ctx context.Context, openURL opener, tag, asset string) (io.ReadCloser, error) {
	loc, api := "latest/download/", "latest"
	if tag != "" {
		loc, api = "download/v"+tag+"/", "tags/v"+tag
	}
	r, err := openURL(ctx, releaseURL+loc+asset)
	if err == nil || ctx.Err() != nil || errors.Is(err, ErrIntegrity) {
		return r, err
	}
	return apiAsset(ctx, openURL, api, asset)
}

func discover(ctx context.Context, current string, key ed25519.PublicKey, openURL opener) (*Manifest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r, err := openAsset(ctx, openURL, "", ManifestFile)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(r, maxMetadata+1))
	r.Close()
	if err != nil {
		return nil, err
	}
	m, err := parse(b, key)
	if err != nil {
		return nil, err
	}
	if newer, e := m.newer(current); e != nil || !newer {
		return nil, e
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return &m, nil
}

func download(ctx context.Context, current, target string, m Manifest, key ed25519.PublicKey, openURL opener, progress Progress) (*Pending, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.Changes = slices.Clone(m.Changes)
	if newer, err := m.newer(current); err != nil || !newer || m.verify(key) != nil {
		return nil, ErrIntegrity
	}
	if !strings.HasSuffix(strings.ToLower(target), ".exe") {
		return nil, ErrDisk
	}
	original, err := hashFile(target)
	if err != nil {
		return nil, ErrBusy
	}
	if progress != nil {
		progress(0, m.Size)
	}
	f, err := newTemp(target)
	if err != nil {
		return nil, ErrDisk
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
		}
	}()
	src, err := openAsset(ctx, openURL, m.Version, Asset)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	if err = stream(ctx, src, f, m, progress); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	keep = true
	return &Pending{file: f, target: target, original: original, manifest: m, key: key}, nil
}

func stream(ctx context.Context, src io.Reader, dst *os.File, m Manifest, progress Progress) error {
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var n int64
	last := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		k, e := src.Read(buf)
		if k > 0 {
			n += int64(k)
			if n > m.Size {
				return ErrIntegrity
			}
			if _, err := dst.Write(buf[:k]); err != nil {
				return ErrDisk
			}
			h.Write(buf[:k])
			if progress != nil && time.Since(last) >= 160*time.Millisecond && n < m.Size {
				progress(n, m.Size)
				last = time.Now()
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if k == 0 {
			return ErrNetwork
		}
	}
	var head [2]byte
	if n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return ErrIntegrity
	}
	if _, err := dst.ReadAt(head[:], 0); err != nil || string(head[:]) != "MZ" {
		return ErrIntegrity
	}
	if dst.Sync() != nil {
		return ErrDisk
	}
	if progress != nil {
		progress(n, n)
	}
	return nil
}
