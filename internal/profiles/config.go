package profiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Only the format version and an opaque user-bound Windows DPAPI blob are
// visible on disk. The encrypted prefix binds each blob to its file type.
type envelope struct {
	Version   int    `json:"version"`
	Protected []byte `json:"protected"`
}

func prefix(file string) []byte {
	return []byte("HShell/v2/" + filepath.Base(file) + "\x00")
}

const maxConfig = 32 << 20

// ReadConfig only identifies legacy data. The caller validates the legacy
// schema before migrating, so corrupt files can never be silently replaced.
func ReadConfig(file string, dst any) (legacy bool, err error) {
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	defer clear(b)
	if err != nil {
		return false, err
	}
	bad := fmt.Errorf("配置格式无效，已保留原文件 %s", file)
	var env envelope
	if len(b) > maxConfig || json.Unmarshal(b, &env) != nil {
		return false, bad
	}
	if env.Version == 2 {
		if len(env.Protected) == 0 {
			return false, bad
		}
		plain, e := unprotect(env.Protected)
		if e != nil {
			return false, fmt.Errorf("无法用当前 Windows 账户解密配置，已保留原文件 %s", file)
		}
		defer clear(plain)
		data, ok := bytes.CutPrefix(plain, prefix(file))
		if !ok || json.Unmarshal(data, dst) != nil {
			return false, bad
		}
		return false, nil
	}
	if env.Protected != nil || env.Version > 1 || env.Version < 0 || json.Unmarshal(b, dst) != nil {
		return false, bad
	}
	return true, nil
}

// Protect first, then write atomically beside the old file. No plaintext
// configuration or intermediate backup is written, including during migration.
func WriteConfig(file string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	defer clear(raw)
	plain := append(prefix(file), raw...)
	defer clear(plain)
	blob, err := protect(plain)
	if err != nil {
		return fmt.Errorf("Windows 无法加密配置: %w", err)
	}
	b, err := json.Marshal(envelope{Version: 2, Protected: blob})
	if err != nil {
		return err
	}
	if len(b) > maxConfig {
		return errors.New("配置大小超过 32 MiB")
	}
	dir := filepath.Dir(file)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".hshell-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}
