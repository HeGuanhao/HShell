//go:build !windows

package remote

import "os"

func installNew(from, to string) error {
	if err := os.Link(from, to); err != nil {
		return err
	}
	return os.Remove(from)
}

func reparse(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
