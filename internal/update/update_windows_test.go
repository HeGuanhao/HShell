package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	version       string
	key           ed25519.PublicKey
	body          []byte
	metadata      []byte
	metadataOpens int
	binaryOpens   int
	fallback      bool
}

func signed(t *testing.T, data []byte, version string) *fixture {
	t.Helper()
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	digest, n, e := Digest(bytes.NewReader(data))
	if e != nil {
		t.Fatal(e)
	}
	m := Manifest{Version: version, Changes: []string{"概览｜改善终端显示", "修复｜修正行号位置"}, Platform: Platform, Size: n, SHA256: digest}
	msg, e := m.Payload()
	if e != nil {
		t.Fatal(e)
	}
	m.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
	b, _ := json.Marshal(m)
	return &fixture{version: version, key: pub, metadata: b, body: data}
}
func (f *fixture) open(ctx context.Context, path string) (io.ReadCloser, error) {
	if f.fallback && strings.HasPrefix(path, releaseURL) {
		return nil, ErrNetwork
	}
	switch path {
	case apiURL + "latest", apiURL + "tags/v" + f.version:
		return io.NopCloser(strings.NewReader(`{"assets":[{"id":1,"name":"HShell-update.json","url":"https://invalid.test/"},{"id":2,"name":"HShell.exe"}]}`)), nil
	case releaseURL + "latest/download/" + ManifestFile, apiURL + "assets/1":
		f.metadataOpens++
		return io.NopCloser(bytes.NewReader(f.metadata)), nil
	case releaseURL + "download/v" + f.version + "/" + Asset, apiURL + "assets/2":
		f.binaryOpens++
		return io.NopCloser(bytes.NewReader(f.body)), nil
	}
	return nil, ErrNetwork
}
func target(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "测试 · HShell.exe")
	if e := os.WriteFile(path, []byte("MZold"), 0600); e != nil {
		t.Fatal(e)
	}
	return path
}
func contents(t *testing.T, path string) string {
	t.Helper()
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return string(data)
}
func unchanged(t *testing.T, path string) {
	t.Helper()
	items, e := os.ReadDir(filepath.Dir(path))
	if e != nil || len(items) != 1 || contents(t, path) != "MZold" {
		t.Fatal("original changed or leaked temp file", items, e)
	}
}
func TestSignedReleaseNotes(t *testing.T) {
	entries := History()
	if len(entries) < 2 || entries[len(entries)-1].Version != "1.0.0" {
		t.Fatal("incomplete history")
	}
	for i, e := range entries {
		if !validNotes(e.Changes) {
			t.Fatal("invalid local notes", e.Version)
		}
		if i > 0 {
			if newer, err := (Manifest{Version: entries[i-1].Version}).newer(e.Version); err != nil || !newer {
				t.Fatal("invalid version order")
			}
		}
	}
	if _, err := ReleaseNotes("0.0.0"); err == nil {
		t.Fatal("publishing a missing log should fail")
	}
	if _, err := ReleaseNotes(entries[0].Version); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{nil, {"概览｜只有概览"}, {"概览｜改进", "新增｜\x00"}, {"概览｜改进", "新增｜\u202e伪装"}, {"概览｜改进", "修复｜" + strings.Repeat("长", 61)}} {
		if validNotes(bad) {
			t.Fatal("accepted malformed log")
		}
	}
	f := signed(t, []byte("MZupdated"), "1.1.0")
	newer, e := discover(t.Context(), "1.0.0", f.key, f.open)
	if e != nil || newer == nil || newer.Summary() != "改善终端显示" || len(newer.Changes) != 2 || f.binaryOpens != 0 {
		t.Fatal("startup did not return just verified notes", e)
	}
	f.metadata = bytes.Replace(f.metadata, []byte("修正行号位置"), []byte("伪造日志"), 1)
	if m, e := discover(t.Context(), "1.0.0", f.key, f.open); m != nil || !errors.Is(e, ErrIntegrity) || f.binaryOpens != 0 {
		t.Fatal("unsigned release notes displayed")
	}
}

// Only tests combine the two steps to exercise installer error handling.
func stageTestUpdate(ctx context.Context, current, path string, key ed25519.PublicKey, open opener, progress Progress) (*Pending, error) {
	approved, err := discover(ctx, current, key, open)
	if err != nil || approved == nil {
		return nil, err
	}
	return download(ctx, current, path, *approved, key, open, progress)
}

func TestCheckOnlyAndDownloadApprovedVersion(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		path := target(t)
		f := signed(t, []byte("MZupdated"), "1.1.0")
		f.fallback = fallback
		var approved *Manifest
		for i := 1; i <= 3; i++ {
			var err error
			approved, err = discover(t.Context(), "1.0.0", f.key, f.open)
			if err != nil || approved == nil || approved.Version != "1.1.0" || f.metadataOpens != i || f.binaryOpens != 0 {
				t.Fatal("a check must read only metadata", err, f.metadataOpens, f.binaryOpens)
			}
			unchanged(t, path)
		}
		// Even if latest changes, download only the version that was displayed.
		f.metadata = signed(t, []byte("MZdifferent"), "1.1.1").metadata
		p, err := download(t.Context(), "1.0.0", path, *approved, f.key, f.open, nil)
		if err != nil || p == nil {
			t.Fatal("approved version could not be staged", err)
		}
		p.Close()
		if p.Version() != "1.1.0" || f.metadataOpens != 3 || f.binaryOpens != 1 {
			t.Fatal("download changed the approved release")
		}
		unchanged(t, path)
	}
}

func TestRejectInvalidApprovalBeforeDownload(t *testing.T) {
	path := target(t)
	f := signed(t, []byte("MZnew"), "1.1.0")
	m, err := discover(t.Context(), "1.0.0", f.key, f.open)
	if err != nil || m == nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		current string
		change  func(*Manifest)
	}{
		{"1.1.0", func(*Manifest) {}},
		{"2.0.0", func(*Manifest) {}},
		{"1.0.0", func(x *Manifest) { x.Version = "1.1.2" }},
		{"1.0.0", func(x *Manifest) { x.Size++ }},
		{"1.0.0", func(x *Manifest) { x.Changes = []string{"概览｜不同的更新", "新增｜其他内容"} }},
		{"1.0.0", func(x *Manifest) { *x = Manifest{} }},
	} {
		bad := *m
		test.change(&bad)
		p, err := download(t.Context(), test.current, path, bad, f.key, f.open, nil)
		if p != nil || !errors.Is(err, ErrIntegrity) || f.binaryOpens != 0 {
			t.Fatal("unapproved target reached the network", err)
		}
		unchanged(t, path)
	}
}

func TestSignedInstallAndCleanup(t *testing.T) {
	for _, alt := range []bool{false, true} {
		path := target(t)
		f := signed(t, []byte("MZupdated"), "1.1.0")
		f.fallback = alt
		var progress []int64
		p, e := stageTestUpdate(t.Context(), "1.0.1", path, f.key, f.open, func(n, total int64) {
			if total != 9 {
				t.Fatal("wrong progress")
			}
			progress = append(progress, n)
		})
		if e != nil || p == nil {
			t.Fatal(e)
		}
		defer p.Close()
		if len(progress) < 2 || progress[0] != 0 || progress[len(progress)-1] != 9 {
			t.Fatal(progress)
		}
		if contents(t, path) != "MZold" {
			t.Fatal("premature update")
		}
		if e = p.Install(); e != nil {
			t.Fatal(e)
		}
		if contents(t, path) != "MZupdated" || contents(t, path+prevSuffix) != "MZold" {
			t.Fatal("replacement or backup missing")
		}
		cleanup(path, releaseKey())
		if contents(t, path+prevSuffix) != "MZold" {
			t.Fatal("untrusted receipt was used")
		}
		cleanup(path, f.key)
		files, e := os.ReadDir(filepath.Dir(path))
		if e != nil || len(files) != 1 {
			t.Fatalf("cleanup failed %v %v", files, e)
		}
	}
}
func TestPreserveOtherInstallation(t *testing.T) {
	path := target(t)
	f := signed(t, []byte("MZnew"), "1.1.0")
	p, e := stageTestUpdate(t.Context(), "1.0.0", path, f.key, f.open, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	if e = os.WriteFile(path, []byte("MZanother-installation"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = p.Install(); !errors.Is(e, ErrBusy) || contents(t, path) != "MZanother-installation" {
		t.Fatal("concurrent installation overwritten", e)
	}
}

// The release channel ships a full, independently signed image. A skipped
// version must not become a prerequisite or trigger multiple downloads.
func TestSkipVersions(t *testing.T) {
	for _, tt := range []struct{ from, to string }{
		{"1.1.0", "1.2.1"}, {"1.9.9", "1.10.0"}, {"1.99.99", "2.0.0"},
		{"1.1.0", "12.34.56"}, {"1.2.0", "1.2.65535"},
	} {
		for _, fallback := range []bool{false, true} {
			channel := "direct"
			if fallback {
				channel = "api"
			}
			t.Run(tt.from+"-to-"+tt.to+"/"+channel, func(t *testing.T) {
				path := target(t)
				// A browser can append " (1)" to a second copy of an EXE.
				renamed := filepath.Join(filepath.Dir(path), "HShell (1).exe")
				if err := os.Rename(path, renamed); err != nil {
					t.Fatal(err)
				}
				path = renamed
				f := signed(t, []byte("MZrelease-"+tt.to), tt.to)
				f.fallback = fallback
				m, err := discover(t.Context(), tt.from, f.key, f.open)
				if err != nil || m == nil || m.Version != tt.to || f.binaryOpens != 0 {
					t.Fatal("failed metadata-only discovery", err)
				}
				unchanged(t, path)
				p, err := download(t.Context(), tt.from, path, *m, f.key, f.open, nil)
				if err != nil || p == nil {
					t.Fatal("cannot stage", err)
				}
				defer p.Close()
				if p.Version() != tt.to || f.metadataOpens != 1 || f.binaryOpens != 1 || contents(t, path) != "MZold" {
					t.Fatal("unexpected extra download or premature install")
				}
				if err = p.Install(); err != nil {
					t.Fatal(err)
				}
				if contents(t, path) != string(f.body) || contents(t, path+prevSuffix) != "MZold" {
					t.Fatal("incomplete replacement")
				}
				cleanup(path, f.key)
				if items, err := os.ReadDir(filepath.Dir(path)); err != nil || len(items) != 1 || items[0].Name() != "HShell (1).exe" {
					t.Fatal("leftovers or name change", items, err)
				}
				for _, ver := range []string{tt.to, "65535.65535.65535"} {
					if update, err := discover(t.Context(), ver, f.key, f.open); err != nil || update != nil || f.binaryOpens != 1 {
						t.Fatal("attempted downgrade or reinstallation", err)
					}
				}
			})
		}
	}
}

func TestNoUpgrade(t *testing.T) {
	path := target(t)
	for _, v := range []string{"1.1.0", "1.1.1", "1.11.0", "2.0.0"} {
		f := signed(t, []byte("MZnew"), "1.1.0")
		if p, e := discover(t.Context(), v, f.key, f.open); p != nil || e != nil || f.binaryOpens != 0 {
			t.Fatal("not newer", v, p, e)
		}
	}
	for _, v := range []string{"1.1", "1.2.3-preview", "+1.0.0", "1.2.-3", "01.0.0", "1.65536.0", "../1/2", "1.2.3/"} {
		if _, e := version(v); e == nil {
			t.Fatal("accepted malformed version", v)
		}
	}
	unchanged(t, path)
}
func TestRejectTamperingAndCancellation(t *testing.T) {
	path := target(t)
	for _, which := range []string{"sig", "key", "version", "size", "body", "extra", "truncated", "header", "during", "cancel", "after", "oversized"} {
		t.Run(which, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := signed(t, []byte("MZnew"), "1.1.0")
			switch which {
			case "sig":
				f.metadata = bytes.Replace(f.metadata, []byte("signature"), []byte("ignored"), 1)
			case "key":
				f.key = releaseKey()
			case "version":
				f.metadata = bytes.Replace(f.metadata, []byte("1.1.0"), []byte("1.9.0"), 1)
			case "size":
				f.metadata = bytes.Replace(f.metadata, []byte(`"size":5`), []byte(`"size":7`), 1)
			case "body":
				f.body[3] ^= 1
			case "extra":
				f.body = append(f.body, '+')
			case "truncated":
				f.body = f.body[:4]
			case "header":
				f = signed(t, []byte("not-an-executable"), "1.1.0")
			case "cancel":
				cancel()
			case "oversized":
				f.metadata = append(f.metadata, bytes.Repeat([]byte(" "), maxMetadata)...)
			}
			p, e := stageTestUpdate(ctx, "1.0.0", path, f.key, f.open, func(int64, int64) {
				if which == "during" {
					cancel()
				}
			})
			if p != nil {
				defer p.Close()
				if which != "after" {
					t.Fatal("unsafe download accepted")
				}
				if _, e = p.file.WriteAt([]byte("!"), 2); e != nil {
					t.Fatal(e)
				}
				e = p.Install()
			}
			if e == nil {
				t.Fatal("missing refusal")
			}
			unchanged(t, path)
		})
	}
}
func TestCancelOrBusy(t *testing.T) {
	path := target(t)
	f := signed(t, []byte("MZnew"), "1.1.0")
	for _, suffix := range []string{"", prevSuffix, receiptSuffix, "locked"} {
		p, e := stageTestUpdate(t.Context(), "1.0.0", path, f.key, f.open, nil)
		if e != nil {
			t.Fatal(e)
		}
		switch suffix {
		case "":
			p.Close()
		case "locked":
			lock, e := os.Open(path)
			if e != nil {
				t.Fatal(e)
			}
			err := p.Install()
			lock.Close()
			if !errors.Is(err, ErrBusy) {
				t.Fatalf("unexpected lock result: %v", err)
			}
		default:
			other := path + suffix
			if e = os.WriteFile(other, []byte("preserve"), 0600); e != nil {
				t.Fatal(e)
			}
			if e = p.Install(); e == nil || contents(t, other) != "preserve" {
				t.Fatalf("overwrote %s", suffix)
			}
			os.Remove(other)
		}
		unchanged(t, path)
	}
}
func TestRedirects(t *testing.T) {
	for _, s := range []string{"http://github.com/a", "https://github.com.other.test/asset", "https://user@github.com/a", "file:///C:/foo", "https://github.com:8443/asset", "https://release-assets.githubusercontent.com.example.com/a", "https://127.0.0.1/"} {
		u, _ := url.Parse(s)
		if allowed(u) {
			t.Fatalf("bad redirect %s", s)
		}
	}
	if len(releaseKey()) != ed25519.PublicKeySize {
		t.Fatal("missing release public key")
	}
}

// Run an isolated copy of the test executable. Windows must allow a rename
// of an image that is still executing. No synthetic update is ever executed.
func TestRunningExecutableSwap(t *testing.T) {
	if dir := os.Getenv("HSHELL_TEMP_SWAP_TEST"); dir != "" {
		exe, e := os.Executable()
		if e != nil || filepath.Dir(exe) != dir || filepath.Base(exe) != "HShell-swap-test.exe" {
			t.Fatal("test path mismatch")
		}
		f := signed(t, []byte("MZtemporary"), "1.1.0")
		p, e := stageTestUpdate(t.Context(), "1.0.0", exe, f.key, f.open, nil)
		if e != nil {
			t.Fatal(e)
		}
		if e = p.Install(); e != nil {
			t.Fatal(e)
		}
		return
	}
	src, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	startHash, e := hashFile(src)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "HShell-swap-test.exe")
	data, e := os.ReadFile(src)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(exe, data, 0700); e != nil {
		t.Fatal(e)
	}
	sub := exec.Command(exe, "-test.run=^TestRunningExecutableSwap$")
	sub.Env = append(os.Environ(), "HSHELL_TEMP_SWAP_TEST="+dir)
	if b, e := sub.CombinedOutput(); e != nil {
		t.Fatalf("%v %s", e, b)
	}
	hash, e := hashFile(exe + prevSuffix)
	if hash != startHash || e != nil || contents(t, exe) != "MZtemporary" {
		t.Fatal("bad backup", e)
	}
}

func TestPublisherArtifacts(t *testing.T) {
	dir := os.Getenv("HSHELL_RELEASE_DIR")
	if dir == "" {
		t.Skip("local release directory not configured")
	}
	path := target(t)
	open := func(ctx context.Context, raw string) (io.ReadCloser, error) {
		switch raw {
		case releaseURL + "latest/download/" + ManifestFile:
			return os.Open(filepath.Join(dir, ManifestFile))
		case releaseURL + "download/v" + os.Getenv("HSHELL_RELEASE_VERSION") + "/" + Asset:
			return os.Open(filepath.Join(dir, Asset))
		}
		return nil, ErrIntegrity
	}
	p, e := stageTestUpdate(t.Context(), "0.0.0", path, releaseKey(), open, nil)
	if e != nil || p == nil {
		t.Fatalf("signed release did not verify: %v", e)
	}
	defer p.Close()
	if e = p.Install(); e != nil {
		t.Fatal(e)
	}
	cleanup(path, releaseKey())
	hash, e := hashFile(path)
	if e != nil || hash != p.manifest.SHA256 {
		t.Fatal("installed file does not match signed hash")
	}
	if contents(t, filepath.Join(dir, "SHA256SUMS.txt")) != hash+"  "+Asset+"\n" {
		t.Fatal("checksum mismatch")
	}
	items, e := os.ReadDir(filepath.Dir(path))
	if e != nil || len(items) != 1 {
		t.Fatal("installation files left behind")
	}
	t.Logf("v%s verified and installed to a temporary directory, %d bytes", p.Version(), p.manifest.Size)
}

func TestPublicRelease(t *testing.T) {
	ver := os.Getenv("HSHELL_VERIFY_RELEASE")
	if ver == "" {
		t.Skip("network test requires explicit version")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	path := target(t)
	if latest, e := Latest(ctx, ver); e != nil || latest != nil {
		t.Fatal("startup found an unexpected update", e)
	}
	previous := "1.0.0"
	entries := History()
	for i, v := range entries {
		if v.Version == ver && i+1 < len(entries) {
			previous = entries[i+1].Version
			break
		}
	}
	latest, e := Latest(ctx, previous)
	if e != nil || latest == nil || latest.Version != ver || latest.Summary() == "" {
		t.Fatal("previous version did not see the signed update notice", e)
	}
	unchanged(t, path)
	t.Log("metadata only", previous, "to", ver, latest.Summary())
	p, e := download(ctx, previous, path, *latest, releaseKey(), openHTTPS, nil)
	if e != nil || p == nil {
		t.Fatal("live signed download", e)
	}
	defer p.Close()
	if p.Version() != ver || p.manifest.Summary() == "" {
		t.Fatal("unexpected version", p.Version())
	}
	t.Log("verified", p.Version(), p.manifest.Size, p.manifest.SHA256)
	p.Close()
	unchanged(t, path)
}
