// Command release signs public updates on the publisher's Windows account.
// It is not linked into HShell.exe.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/update"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	initKey := flag.Bool("init", false, "create an encrypted release key once and print only its public half")
	dir := flag.String("dir", "build/release", "directory containing the MSI")
	ver := flag.String("version", "", "release version, such as 1.4.0")
	flag.Parse()
	base, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	// MSI and the previous raw-EXE protocol never share signing keys.
	keyPath := filepath.Join(base, "HShell-Publisher", "msi-release-key.dpapi")
	var seed []byte
	if *initKey {
		if _, err = os.Lstat(keyPath); errors.Is(err, os.ErrNotExist) {
			seed = make([]byte, ed25519.SeedSize)
			defer clear(seed)
			if _, err = rand.Read(seed); err != nil {
				return err
			}
			if err = profiles.WriteConfig(keyPath, seed); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	legacy, err := profiles.ReadConfig(keyPath, &seed)
	defer clear(seed)
	if err != nil || legacy || len(seed) != ed25519.SeedSize {
		return errors.New("无法读取本机发布密钥")
	}
	key := ed25519.NewKeyFromSeed(seed)
	defer clear(key)
	if *initKey {
		fmt.Println(base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
		return nil
	}
	file, err := os.Open(filepath.Join(*dir, update.Asset))
	if err != nil {
		return err
	}
	defer file.Close()
	hash, n, err := update.Digest(file)
	if err != nil {
		return err
	}
	notes, err := update.ReleaseNotes(*ver)
	if err != nil {
		return err
	}
	m := update.Manifest{Version: *ver, Changes: notes, Platform: update.Platform, Size: n, SHA256: hash}
	msg, err := m.Payload()
	if err != nil {
		return err
	}
	m.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, msg))
	if err = m.Verify(); err != nil {
		return errors.New("发布密钥与程序内置的公钥不匹配")
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(*dir, update.ManifestFile), append(data, '\n'), 0644); err != nil {
		return err
	}
	comment, err := m.ReleaseMarker()
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(*dir, "msi-marker.txt"), []byte(comment+"\n"), 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*dir, "SHA256SUMS.txt"), []byte(hash+"  "+update.Asset+"\n"), 0644)
}
