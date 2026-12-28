package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/update"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

const (
	maxPassphrase = 1024
	maxBackup     = 16 << 10
)

func localKeyPath() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	// Keep the existing MSI channel separate from the old raw-EXE key.
	return filepath.Join(base, "HShell-Publisher", "msi-release-key.dpapi"), nil
}

func readLocal(file string) (ed25519.PrivateKey, error) {
	var seed []byte
	legacy, err := profiles.ReadConfig(file, &seed)
	defer clear(seed)
	if err != nil || legacy || len(seed) != ed25519.SeedSize {
		return nil, errors.New("无法读取当前账户的发布密钥。请用 -import-key 导入备份，或用 -key 直接签名。换机请勿运行 -init")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// Stage with the same base name because DPAPI configuration files are bound
// to it. Link the verified file into place without a check-then-replace race.
func installKey(file string, key ed25519.PrivateKey) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(dir, ".import-")
	if err != nil {
		return err
	}
	defer os.Remove(staging)
	tmp := filepath.Join(staging, filepath.Base(file))
	defer os.Remove(tmp)
	if err := profiles.WriteConfig(tmp, key[:ed25519.SeedSize]); err != nil {
		return err
	}
	copyKey, err := readLocal(tmp)
	if err != nil {
		return err
	}
	defer clear(copyKey)
	if !copyKey.Equal(key) {
		return errors.New("本地密钥保存校验失败")
	}
	if err := os.Link(tmp, file); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		existing, err := readLocal(file)
		defer clear(existing)
		if err != nil || !existing.Equal(key) {
			return errors.New("本机已有其他密钥或无法读取，已保留原文件，未导入。可用 -key 直接签名")
		}
	}
	return nil
}

func checkPublisher(key ed25519.PrivateKey) error {
	if !update.IsReleaseKey(key.Public().(ed25519.PublicKey)) {
		return errors.New("发布密钥与程序内置的公钥不匹配")
	}
	return nil
}

func readPassphrase(stdin, creating bool) ([]byte, error) {
	fd := int(os.Stdin.Fd())
	if stdin {
		if term.IsTerminal(fd) {
			return nil, errors.New("-passphrase-stdin 只允许从管道或重定向读取")
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxPassphrase+3))
		if err != nil {
			clear(raw)
			return nil, errors.New("无法读取口令")
		}
		pass := bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r"))
		if err := validatePassphrase(pass, creating); err != nil {
			clear(raw)
			return nil, err
		}
		return pass, nil
	}
	if !term.IsTerminal(fd) {
		return nil, errors.New("请在终端中输入口令，自动化签名可显式指定 -passphrase-stdin")
	}
	prompt := func(message string) ([]byte, error) {
		fmt.Fprint(os.Stderr, message)
		p, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return p, err
	}
	pass, err := prompt("发布密钥口令（输入不显示）　")
	if err == nil {
		err = validatePassphrase(pass, creating)
	}
	if err == nil && creating {
		again, e := prompt("再次输入口令　")
		if e != nil || !bytes.Equal(pass, again) {
			err = errors.New("两次口令不一致，未写入备份")
		}
		clear(again)
	}
	if err != nil {
		clear(pass)
		return nil, err
	}
	return pass, nil
}

func validatePassphrase(pass []byte, creating bool) error {
	if len(bytes.TrimSpace(pass)) == 0 || len(pass) > maxPassphrase || bytes.ContainsAny(pass, "\r\n\x00") {
		return errors.New("请输入单行、非空且不超过 1024 字节的口令")
	}
	if creating && utf8.RuneCount(bytes.TrimSpace(pass)) < 16 {
		return errors.New("导出口令请至少使用 16 个字符")
	}
	return nil
}

func exportKey(file string, key ed25519.PrivateKey, pass []byte) error {
	if filepath.Ext(file) != ".hshellkey" {
		return errors.New("请在仓库和发布目录之外选用 .hshellkey 后缀保存加密备份")
	}
	if err := validatePassphrase(pass, true); err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "HShell MSI publisher", pass)
	if err != nil {
		return errors.New("无法加密发布密钥")
	}
	data := pem.EncodeToMemory(block)
	defer clear(data)
	recovered, err := decodeBackup(data, pass)
	defer clear(recovered)
	if err != nil || !key.Equal(recovered) {
		return errors.New("导出前的密钥回读校验失败")
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(file)
	}
	return err
}

func openBackup(file string, stdin bool) (ed25519.PrivateKey, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBackup+1))
	defer clear(data)
	if err != nil || len(data) == 0 || len(data) > maxBackup {
		return nil, errors.New("发布密钥备份大小无效或不可读")
	}
	pass, err := readPassphrase(stdin, false)
	if err != nil {
		return nil, err
	}
	defer clear(pass)
	key, err := decodeBackup(data, pass)
	if err != nil {
		return nil, err
	}
	if err := checkPublisher(key); err != nil {
		clear(key)
		return nil, err
	}
	return key, nil
}

func decodeBackup(data, pass []byte) (ed25519.PrivateKey, error) {
	invalid := errors.New("备份口令不正确，或文件不是有效的加密 Ed25519 发布密钥")
	if len(pass) == 0 || !bytes.HasPrefix(data, []byte("-----BEGIN OPENSSH PRIVATE KEY-----")) {
		return nil, invalid
	}
	raw, err := ssh.ParseRawPrivateKeyWithPassphrase(data, pass)
	if err != nil {
		return nil, invalid
	}
	stored, ok := raw.(*ed25519.PrivateKey)
	if !ok || len(*stored) != ed25519.PrivateKeySize {
		return nil, invalid
	}
	defer clear(*stored)
	// Reconstruct the public half from the seed rather than trusting the
	// public bytes recorded in the portable file.
	key := ed25519.NewKeyFromSeed((*stored)[:ed25519.SeedSize])
	if !key.Equal(*stored) {
		clear(key)
		return nil, invalid
	}
	return key, nil
}
