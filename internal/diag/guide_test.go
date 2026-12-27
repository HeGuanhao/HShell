package diag

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestGuideCoverage(t *testing.T) {
	seen := map[Code]bool{}
	for _, item := range Search("") {
		if seen[item.Code] || item.Title == "" || item.Advice == "" {
			t.Fatalf("duplicate or incomplete entry %#v", item)
		}
		seen[item.Code] = true
		if got := Search(" " + strings.ToLower(string(item.Code)) + " "); len(got) != 1 || got[0] != item {
			t.Fatal("exact lookup failed", item.Code)
		}
	}
	if len(Search("指纹")) < 2 || len(Search("1618")) != 1 || len(Search("unrecognized-code")) != 0 {
		t.Fatal("keyword or MSI code lookup failed")
	}
	// The setup DLL and WiX UI cannot import Go. Require their codes and
	// every exported Go code to resolve in the same published guide.
	for _, file := range []string{"guide.go", "../../installer/actions.cpp", "../../installer/cleanup.h", "../../installer/HShell.wxs"} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		codes := regexp.MustCompile("HS[0-9]{4}").FindAllString(string(source), -1)
		if len(codes) == 0 {
			t.Fatal("no codes found", file)
		}
		for _, code := range codes {
			if !seen[Code(code)] {
				t.Fatal("missing help", code, file)
			}
		}
	}
	if _, known := Lookup("invalid"); known {
		t.Fatal("unknown code")
	}
}

func TestClassificationPreservesCause(t *testing.T) {
	cause := fs.ErrPermission
	e := fmt.Errorf("outer: %w", Errorf(Protect, "protect: %w", cause))
	if Of(e, Other) != Protect || !errors.Is(e, cause) || e.Error() != "outer: protect: "+cause.Error() {
		t.Fatal("wrapped error lost details", e)
	}
	if Of(errors.New("unknown"), "") != Other || Of(nil, Other) != "" || With(Format, nil) != nil || Of(cause, Other) != Access {
		t.Fatal("fallback code")
	}
	if Of(&net.DNSError{Err: "fixture"}, SSH) != DNS {
		t.Fatal("lookup failure")
	}
	if Decrypt.Text("details") != "HS2005 · details" {
		t.Fatal("unexpected display format")
	}
}
