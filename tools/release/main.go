// Command release signs public updates. It is not linked into HShell.exe.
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

	"github.com/HeGuanhao/HShell/internal/update"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("release", flag.ContinueOnError)
	initKey := flags.Bool("init", false, "initialise a new channel and print only the public key; never use to migrate")
	export := flags.String("export-key", "", "export the local publisher key to a new encrypted .hshellkey file")
	restore := flags.String("import-key", "", "install an encrypted backup for this Windows account without replacing an existing key")
	portable := flags.String("key", "", "sign directly with an encrypted backup without accessing the local key")
	stdin := flags.Bool("passphrase-stdin", false, "read one passphrase from redirected stdin instead of prompting")
	dir := flags.String("dir", "build/release", "directory containing the MSI")
	ver := flags.String("version", "", "release version, such as 1.4.2")
	if err := flags.Parse(args); err != nil {
		return err
	}
	var modes int
	var invalid bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "export-key", "import-key", "key":
			modes++
			if f.Value.String() == "" {
				invalid = true
			}
		}
	})
	if flags.NArg() > 0 || invalid || modes > 1 || *initKey && modes != 0 || *stdin && modes != 1 {
		return errors.New("请单独使用 -init、-export-key、-import-key 或 -key 并提供有效路径，口令不可放在命令行")
	}
	if *initKey || *export != "" || *restore != "" {
		if *ver != "" {
			return errors.New("密钥管理和签发版本必须分开运行")
		}
	} else if _, err := update.ReleaseNotes(*ver); err != nil {
		return err
	}

	// A portable signing run does not even need a Windows profile.
	if *portable != "" {
		key, err := openBackup(*portable, *stdin)
		if err != nil {
			return err
		}
		defer clear(key)
		return sign(*dir, *ver, key)
	}
	file, err := localKeyPath()
	if err != nil {
		return err
	}
	if *restore != "" {
		key, err := openBackup(*restore, *stdin)
		if err != nil {
			return err
		}
		defer clear(key)
		if err := installKey(file, key); err != nil {
			return err
		}
		fmt.Println("已核对并配置当前账户的发布密钥，可直接使用 -SignUpdate。")
		return nil
	}
	if *initKey {
		return initChannel(file)
	}
	key, err := readLocal(file)
	if err != nil {
		return err
	}
	defer clear(key)
	if *export != "" {
		if err := checkPublisher(key); err != nil {
			return err
		}
		pass, err := readPassphrase(*stdin, true)
		if err != nil {
			return err
		}
		defer clear(pass)
		if err := exportKey(*export, key, pass); err != nil {
			return err
		}
		fmt.Println("已导出加密发布密钥，请分开保管备份和口令。")
		return nil
	}
	return sign(*dir, *ver, key)
}

func initChannel(file string) error {
	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		defer clear(key)
		if err := installKey(file, key); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	key, err := readLocal(file)
	if err != nil {
		return err
	}
	defer clear(key)
	fmt.Println(base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
	return nil
}

func sign(dir, ver string, key ed25519.PrivateKey) error {
	file, err := os.Open(filepath.Join(dir, update.Asset))
	if err != nil {
		return err
	}
	defer file.Close()
	hash, n, err := update.Digest(file)
	if err != nil {
		return err
	}
	notes, err := update.ReleaseNotes(ver)
	if err != nil {
		return err
	}
	m := update.Manifest{Version: ver, Changes: notes, Platform: update.Platform, Size: n, SHA256: hash}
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
	if err = os.WriteFile(filepath.Join(dir, update.ManifestFile), append(data, '\n'), 0644); err != nil {
		return err
	}
	comment, err := m.ReleaseMarker()
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, "msi-marker.txt"), []byte(comment+"\n"), 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "SHA256SUMS.txt"), []byte(hash+"  "+update.Asset+"\n"), 0644)
}
