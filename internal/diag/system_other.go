//go:build !windows

package diag

func systemCode(error) Code { return "" }
