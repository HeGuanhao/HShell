//go:build !windows && !linux

package remote

import "errors"

// Refuse to emulate atomic no-replace with a racy stat followed by rename.
func installNewFolder(from, to string) error { return errors.ErrUnsupported }
