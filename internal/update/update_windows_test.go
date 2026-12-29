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
	"path/filepath"
	"slices"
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

func signed(t *testing.T, data []byte, version string, extra ...string) *fixture {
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
	m.Changes = append(m.Changes, extra...)
	msg, e := m.Payload()
	if e != nil {
		t.Fatal(e)
	}
	m.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
	b, _ := json.Marshal(m)
	return &fixture{version: version, key: pub, metadata: b, body: data}
}
func (f *fixture) release() []byte {
	var m Manifest
	json.Unmarshal(f.metadata, &m)
	body := "Release notes\n\n" + marker + base64.StdEncoding.EncodeToString(f.metadata) + " -->"
	b, _ := json.Marshal(map[string]any{"tag_name": "v" + f.version, "body": body, "assets": []any{map[string]any{"id": 2, "name": Asset, "size": m.Size, "digest": "sha256:" + m.SHA256, "url": "https://invalid.test/"}}})
	return b
}

func (f *fixture) open(ctx context.Context, path string) (io.ReadCloser, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f.fallback && strings.HasPrefix(path, releaseURL) {
		return nil, ErrNetwork
	}
	switch path {
	case apiURL + "latest":
		f.metadataOpens++
		return io.NopCloser(bytes.NewReader(f.release())), nil
	case apiURL + "tags/v" + f.version:
		return io.NopCloser(bytes.NewReader(f.release())), nil
	case releaseURL + "download/v" + f.version + "/" + Asset, apiURL + "assets/2":
		f.binaryOpens++
		return io.NopCloser(bytes.NewReader(f.body)), nil
	}
	return nil, ErrNetwork
}

func target(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "HShell.exe"), []byte("MZold"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "data", "updates")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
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
	items, e := os.ReadDir(path)
	if e != nil || len(items) != 0 || contents(t, filepath.Join(path, "..", "..", "HShell.exe")) != "MZold" {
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
	f := signed(t, []byte(msiHeader+"updated"), "1.1.0")
	newer, e := discover(t.Context(), "1.0.0", f.key, f.open)
	if e != nil || newer == nil || newer.Summary() != "改善终端显示" || len(newer.Changes) != 2 || f.binaryOpens != 0 {
		t.Fatal("startup did not return just verified notes", e)
	}
	f.metadata = bytes.Replace(f.metadata, []byte("修正行号位置"), []byte("伪造日志"), 1)
	if m, e := discover(t.Context(), "1.0.0", f.key, f.open); m != nil || !errors.Is(e, ErrIntegrity) || f.binaryOpens != 0 {
		t.Fatal("unsigned release notes displayed")
	}
}

func TestSignedManualUpgradeNotice(t *testing.T) {
	f := signed(t, []byte(msiHeader+"next"), "3.0.0", minimumPrefix+"2.0.0")
	if got, err := discover(t.Context(), "1.9.9", f.key, f.open); got != nil || !errors.Is(err, ErrManual) {
		t.Fatalf("expected explicit manual notice: %v, %v", got, err)
	}
	m, err := discover(t.Context(), "2.0.0", f.key, f.open)
	if err != nil || m == nil {
		t.Fatal("minimum version should upgrade normally", err)
	}
	dir := target(t)
	if p, err := download(t.Context(), "1.9.9", dir, *m, f.key, f.open, nil); p != nil || !errors.Is(err, ErrManual) {
		t.Fatal("manual-only download was allowed", err)
	}
	unchanged(t, dir)
	f.metadata = bytes.Replace(f.metadata, []byte("最低版本 v2"), []byte("最低版本 v1"), 1)
	if m, err := discover(t.Context(), "1.9.9", f.key, f.open); m != nil || !errors.Is(err, ErrIntegrity) || f.binaryOpens != 0 {
		t.Fatal("trusted a tampered minimum", err)
	}
	for _, notes := range [][]string{{minimumPrefix + "broken"}, {minimumPrefix + "1.0.0", minimumPrefix + "2.0.0"}, {minimumPrefix + "9.0.0"}} {
		m.Changes = append([]string{"概览｜升级测试"}, notes...)
		if _, err := m.Payload(); !errors.Is(err, ErrIntegrity) {
			t.Fatal("invalid release policy", notes)
		}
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
		f := signed(t, []byte(msiHeader+"updated"), "1.1.0")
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
	f := signed(t, []byte(msiHeader+"new"), "1.1.0")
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

func TestInAppInstallerCommand(t *testing.T) {
	name := filepath.Join(t.TempDir(), "中文 更新", "hshell-app.msi")
	for _, relaunch := range []bool{false, true} {
		cmd, err := installerCommand(name, relaunch)
		if err != nil {
			t.Fatal(err)
		}
		mode := "HSAPPUPDATE=exit"
		if relaunch {
			mode = "HSAPPUPDATE=restart"
		}
		if !filepath.IsAbs(cmd.Dir) || cmd.Path != filepath.Join(cmd.Dir, "msiexec.exe") ||
			!slices.Equal(cmd.Args[1:], []string{"/i", name, "/quiet", "/norestart", mode}) {
			t.Fatal("unexpected MSI command", cmd.Args)
		}
	}
}

func TestSignedMSIHandoffAndCleanup(t *testing.T) {
	dir := target(t)
	f := signed(t, []byte(msiHeader+"payload"), "2.0.0")
	var progress []int64
	p, err := stageTestUpdate(t.Context(), "1.4.0", dir, f.key, f.open, func(received, total int64) {
		if total != int64(len(f.body)) {
			t.Fatal("wrong progress total")
		}
		progress = append(progress, received)
	})
	if err != nil || p == nil {
		t.Fatal(err)
	}
	defer p.Close()
	if len(progress) < 2 || progress[0] != 0 || progress[len(progress)-1] != p.manifest.Size {
		t.Fatal("wrong progress")
	}
	path := p.file.Name()
	if filepath.Dir(path) != dir || filepath.Ext(path) != ".msi" {
		t.Fatal("wrong staging path")
	}
	called := false
	err = p.handoff(func(file *os.File) error {
		called = true
		if !matches(file, p.manifest) || contents(t, file.Name()) != string(f.body) {
			t.Fatal("incorrect package")
		}
		if err := os.WriteFile(file.Name(), []byte("changed"), 0600); err == nil {
			t.Fatal("package not locked against writes")
		}
		if err := os.Remove(file.Name()); err == nil {
			t.Fatal("package not locked against deletion")
		}
		if missed := cleanup(dir, f.key, "1.4.0"); missed != "" {
			t.Fatal("busy installer reported as failed")
		}
		if _, err := os.Stat(file.Name()); err != nil {
			t.Fatal("deleted while in use")
		}
		return nil
	})
	if err != nil || !called || p.file != nil {
		t.Fatal("handoff", called, err)
	}
	if err := p.handoff(nil); !errors.Is(err, ErrIntegrity) {
		t.Fatal("repeat handoff")
	}
	if missed := cleanup(dir, releaseKey(), "1.4.0"); missed != "" {
		t.Fatal("reported an untrusted receipt")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("incorrect key removed MSI")
	}
	if missed := cleanup(dir, f.key, "1.4.0"); missed != "2.0.0" {
		t.Fatal("no interrupted update notice", missed)
	}
	if missed := cleanup(dir, f.key, "1.4.0"); missed != "" {
		t.Fatal("reported the same update twice")
	}
	unchanged(t, dir)
}

func TestPreserveModifiedPackages(t *testing.T) {
	dir := target(t)
	f := signed(t, []byte(msiHeader+"payload"), "1.5.0")
	p, err := stageTestUpdate(t.Context(), "1.4.0", dir, f.key, f.open, nil)
	if err != nil || p == nil {
		t.Fatal(err)
	}
	name := p.file.Name()
	if err := p.handoff(func(*os.File) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("personal"), 0600); err != nil {
		t.Fatal(err)
	}
	if missed := cleanup(dir, f.key, "1.4.0"); missed != "" {
		t.Fatal("reported an altered package")
	}
	if contents(t, name) != "personal" {
		t.Fatal("deleted a changed file")
	}
}

func TestReleaseWithLinuxAssets(t *testing.T) {
	f := signed(t, []byte(msiHeader+"payload"), "1.6.0")
	var r map[string]any
	if err := json.Unmarshal(f.release(), &r); err != nil {
		t.Fatal(err)
	}
	r["assets"] = []any{
		map[string]any{"name": "HShell-linux-amd64.deb", "size": 123},
		r["assets"].([]any)[0],
		map[string]any{"name": "HShell-linux-amd64.tar.gz", "size": 456},
	}
	body, _ := json.Marshal(r)
	if m, err := parseRelease(body, f.key); err != nil || m.Version != "1.6.0" {
		t.Fatal("Windows package missing from multi-platform release", err)
	}
}

func TestVerifyReleaseBody(t *testing.T) {
	f := signed(t, []byte(msiHeader+"ok"), "1.5.0")
	for _, change := range []func(map[string]any){
		func(r map[string]any) { r["tag_name"] = "v1.5.1" },
		func(r map[string]any) { r["draft"] = true },
		func(r map[string]any) { r["prerelease"] = true },
		func(r map[string]any) { r["body"] = r["body"].(string) + marker },
		func(r map[string]any) { r["body"] = "no metadata" },
		func(r map[string]any) { r["body"] = marker + "not-base64 -->" },
		func(r map[string]any) { r["body"] = marker + strings.Repeat("x", maxMetadata*2) + " -->" },
		func(r map[string]any) { r["assets"] = nil },
		func(r map[string]any) { r["assets"] = append(r["assets"].([]any), r["assets"].([]any)[0]) },
		func(r map[string]any) { r["assets"].([]any)[0].(map[string]any)["name"] = "HShell.exe" },
		func(r map[string]any) { r["assets"].([]any)[0].(map[string]any)["size"] = 500 },
		func(r map[string]any) { r["assets"].([]any)[0].(map[string]any)["digest"] = "sha256:bad" },
	} {
		var r map[string]any
		if err := json.Unmarshal(f.release(), &r); err != nil {
			t.Fatal(err)
		}
		change(r)
		b, _ := json.Marshal(r)
		if _, err := parseRelease(b, f.key); !errors.Is(err, ErrIntegrity) {
			t.Fatal("accepted invalid release")
		}
	}
	for _, current := range []string{"1.5.0", "1.6.0", "2.0.0"} {
		if got, e := discover(t.Context(), current, f.key, f.open); got != nil || e != nil {
			t.Fatal("wrong downgrade detection", e)
		}
	}
	for _, bad := range []string{"1.0", "1.0.0-beta", "01.0.0", "1.0.65536", "1.-1.0"} {
		if _, err := version(bad); err == nil {
			t.Fatal("accepted invalid version", bad)
		}
	}
	if f.binaryOpens != 0 {
		t.Fatal("unexpected download")
	}
}

func TestRejectTamperingAndCancellation(t *testing.T) {
	dir := target(t)
	for _, data := range [][]byte{[]byte(msiHeader + "valid"), []byte("MZold-release")} {
		f := signed(t, data, "1.5.0")
		for _, body := range [][]byte{data[:len(data)-1], append(bytes.Clone(data), 0), bytes.Repeat([]byte{'X'}, len(data)), []byte("MZold-release")} {
			f.body = body
			p, err := stageTestUpdate(t.Context(), "1.4.0", dir, f.key, f.open, nil)
			if p != nil || !errors.Is(err, ErrIntegrity) {
				t.Fatal("invalid package accepted", err)
			}
			unchanged(t, dir)
		}
	}
	f := signed(t, []byte(msiHeader+"valid"), "1.5.0")
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		if before {
			cancel()
		}
		p, err := stageTestUpdate(ctx, "1.4.0", dir, f.key, f.open, func(int64, int64) { cancel() })
		cancel()
		if p != nil || !errors.Is(err, context.Canceled) {
			t.Fatal("accepted canceled download", err)
		}
		unchanged(t, dir)
	}
	for _, kind := range []string{"file", "manifest", "busy", "close"} {
		p, err := stageTestUpdate(t.Context(), "1.4.0", dir, f.key, f.open, nil)
		if err != nil || p == nil {
			t.Fatal(err)
		}
		want := ErrIntegrity
		switch kind {
		case "file":
			if _, err := p.file.WriteAt([]byte("x"), 8); err != nil {
				t.Fatal(err)
			}
		case "manifest":
			p.manifest.Signature = ""
		case "busy":
			want = ErrBusy
		case "close":
			p.Close()
		}
		if err := p.handoff(func(*os.File) error {
			if kind != "busy" {
				t.Fatal("invalid package sent to installer")
			}
			return errors.New("unavailable")
		}); !errors.Is(err, want) {
			t.Fatal(kind, err)
		}
		unchanged(t, dir)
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

func TestPublisherArtifacts(t *testing.T) {
	dir := os.Getenv("HSHELL_RELEASE_DIR")
	if dir == "" {
		t.Skip("local release directory not configured")
	}
	raw := contents(t, filepath.Join(dir, ManifestFile))
	m, err := parse([]byte(raw), releaseKey())
	if err != nil || m.Version != History()[0].Version {
		t.Fatal("invalid release manifest", err)
	}
	comment, err := m.ReleaseMarker()
	if err != nil || contents(t, filepath.Join(dir, "msi-marker.txt")) != comment+"\n" {
		t.Fatal("release body metadata mismatch", err)
	}
	if contents(t, filepath.Join(dir, "SHA256SUMS.txt")) != m.SHA256+"  "+Asset+"\n" {
		t.Fatal("checksum mismatch")
	}
	f := fixture{version: m.Version, metadata: []byte(raw)}
	release := f.release()
	if path := os.Getenv("HSHELL_RELEASE_JSON"); path != "" {
		release = []byte(contents(t, path))
	}
	open := func(ctx context.Context, path string) (io.ReadCloser, error) {
		if path == apiURL+"latest" {
			return io.NopCloser(bytes.NewReader(release)), nil
		}
		if path == releaseURL+"download/v"+m.Version+"/"+Asset {
			return os.Open(filepath.Join(dir, Asset))
		}
		return nil, ErrIntegrity
	}
	dest := target(t)
	p, err := stageTestUpdate(t.Context(), "0.0.0", dest, releaseKey(), open, nil)
	if err != nil || p == nil {
		t.Fatal("release did not verify", err)
	}
	defer p.Close()
	if err := p.handoff(func(file *os.File) error {
		if !matches(file, m) {
			t.Fatal("download does not match published payload")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if missed := cleanup(dest, releaseKey(), p.Version()); missed != "" {
		t.Fatal("reported a completed update", missed)
	}
	unchanged(t, dest)
	t.Log("verified signed MSI", m.Version, m.Size, m.SHA256)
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
