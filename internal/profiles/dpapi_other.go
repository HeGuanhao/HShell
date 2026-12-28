//go:build !windows && !linux

package profiles

import "errors"

func protect([]byte) ([]byte, error)   { return nil, errors.New("需要 Windows DPAPI") }
func unprotect([]byte) ([]byte, error) { return nil, errors.New("需要 Windows DPAPI") }
