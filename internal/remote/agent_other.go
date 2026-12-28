//go:build !windows && !linux

package remote

import (
	"context"
	"errors"
	"golang.org/x/crypto/ssh"
)

func localAgent(context.Context) (ssh.AuthMethod, func(), error) {
	return nil, nil, errors.New("仅 Windows 支持 OpenSSH Agent")
}
