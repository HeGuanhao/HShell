package remote

import (
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/HeGuanhao/HShell/internal/diag"
)

func TestConnectionProblemCodes(t *testing.T) {
	for _, test := range []struct {
		err  error
		code diag.Code
	}{
		{errStop, ""},
		{io.ErrUnexpectedEOF, diag.Disconnected},
		{errors.New("ssh: unable to authenticate"), diag.Auth},
		{errors.New("no common algorithm"), diag.Algorithm},
		{errors.New("connection refused"), diag.Refused},
		{errors.New("i/o timeout"), diag.Timeout},
		{&net.DNSError{Err: "no entry"}, diag.DNS},
		{diag.Errorf(diag.Jump, "jump: %w", errors.New("unable to authenticate")), diag.Jump},
		{fmt.Errorf("wrapped: %w", errSecret), diag.Secret},
		{diag.New(diag.Fingerprint, "key changed"), diag.Fingerprint},
		{errors.New("other problem"), diag.SSH},
	} {
		if code, msg := connectionProblem(test.err); code != test.code || msg == "" {
			t.Fatalf("got %s %q, want %s", code, msg, test.code)
		}
	}
	if diag.Of(ErrOutcomeUnknown, diag.Other) != diag.UnknownResult || diag.Of(ErrFileTimeout, diag.Other) != diag.FileTimeout {
		t.Fatal("file problem codes")
	}
}
