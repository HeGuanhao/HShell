package profiles

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Linux keeps the data key separate from the encrypted configuration. Anyone
// with access to both (including other processes of this UID) can read it.
func LinuxDirectory(base string) (string, error) {
	if !filepath.IsAbs(base) {
		return "", errors.New("HShell 数据目录必须是绝对路径")
	}
	dir := filepath.Join(base, "hshell")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", fmt.Errorf("目录必须归当前用户所有，权限为 0700，请检查 %s", dir)
	}
	return dir, nil
}

func linuxCipher(create bool) (cipher.AEAD, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		base = filepath.Join(home, ".local", "share")
	}
	dir, err := LinuxDirectory(base)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "profile.key")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if create && errors.Is(err, os.ErrNotExist) {
		// Publish the new key only after the complete file is durable.
		// A concurrent first launch must never replace an existing key.
		if err = createLinuxKey(dir, path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		return linuxCipher(false)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 ||
		info.Mode().Perm()&0077 != 0 || info.Size() != 32 {
		return nil, errors.New("HShell 配置密钥的类型、权限或长度异常，已保留原文件")
	}
	var key [32]byte
	defer clear(key[:])
	if _, err = io.ReadFull(f, key[:]); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func createLinuxKey(dir, path string) error {
	f, err := os.CreateTemp(dir, ".hshell-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	var key [32]byte
	defer clear(key[:])
	rand.Read(key[:])
	if _, err = f.Write(key[:]); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

func protect(data []byte) ([]byte, error) {
	aead, err := linuxCipher(true)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, data, nil), nil
}

func unprotect(blob []byte) ([]byte, error) {
	aead, err := linuxCipher(false)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nil, blob, nil)
}
