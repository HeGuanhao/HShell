package main

import (
	"path/filepath"
	"testing"
)

func TestSuggestedDownloadName(t *testing.T) {
	for raw, want := range map[string]string{
		"/home/doc/中文 文档.md":    "中文 文档.md",
		"/folder/CON":           "download.dat",
		"/folder/..":            "download.dat",
		"/app/evil.exe:details": "evil.exe_details",
		"/folder/a\\test":       "a_test",
	} {
		if got := suggestedName(raw); got != want || !filepath.IsLocal(got) || filepath.Base(got) != got {
			t.Errorf("%q => %q, want %q", raw, got, want)
		}
	}
}
