// Package diag attaches stable, searchable codes without changing the
// underlying error text, errors.Is or errors.As behaviour.
package diag

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"
)

type Code string

const (
	InstallPath     Code = "HS1001"
	PathLength      Code = "HS1002"
	Picker          Code = "HS1003"
	Running         Code = "HS1004"
	UpgradePath     Code = "HS1005"
	ExistingExe     Code = "HS1006"
	DataConflict    Code = "HS1007"
	DesktopLink     Code = "HS1008"
	MenuLink        Code = "HS1009"
	StartupLink     Code = "HS1010"
	Downgrade       Code = "HS1011"
	Platform        Code = "HS1012"
	Removal         Code = "HS1013"
	DataRoot        Code = "HS2001"
	Marker          Code = "HS2002"
	Import          Code = "HS2003"
	Format          Code = "HS2004"
	Decrypt         Code = "HS2005"
	Protect         Code = "HS2006"
	ConfigLimit     Code = "HS2007"
	Missing         Code = "HS2008"
	Profile         Code = "HS2009"
	Port            Code = "HS2010"
	Secret          Code = "HS2011"
	Route           Code = "HS2012"
	OpenSSH         Code = "HS2013"
	Workspace       Code = "HS2014"
	Transcript      Code = "HS2015"
	ConfigWrite     Code = "HS2016"
	DNS             Code = "HS3001"
	Refused         Code = "HS3002"
	Timeout         Code = "HS3003"
	Auth            Code = "HS3004"
	Key             Code = "HS3005"
	Agent           Code = "HS3006"
	Challenge       Code = "HS3007"
	Fingerprint     Code = "HS3008"
	Algorithm       Code = "HS3009"
	Jump            Code = "HS3010"
	Shell           Code = "HS3011"
	Disconnected    Code = "HS3012"
	Forward         Code = "HS3013"
	Monitor         Code = "HS3014"
	Terminal        Code = "HS3015"
	SSH             Code = "HS3016"
	Idle            Code = "HS3017"
	SFTP            Code = "HS4001"
	FileTimeout     Code = "HS4002"
	UnknownResult   Code = "HS4003"
	FilePath        Code = "HS4004"
	Stale           Code = "HS4005"
	Exists          Code = "HS4006"
	Permissions     Code = "HS4007"
	Busy            Code = "HS4008"
	Limit           Code = "HS4009"
	Checkpoint      Code = "HS4010"
	Owner           Code = "HS4011"
	Checksum        Code = "HS4012"
	Transfer        Code = "HS4013"
	TextEncoding    Code = "HS4014"
	Document        Code = "HS4015"
	Archive         Code = "HS4016"
	FileIO          Code = "HS4017"
	TreeSupport     Code = "HS4018"
	TreeGuard       Code = "HS4019"
	TreeIncomplete  Code = "HS4020"
	ChannelLimit    Code = "HS4021"
	Instance        Code = "HS5001"
	Window          Code = "HS5002"
	Tray            Code = "HS5003"
	Clipboard       Code = "HS5004"
	Input           Code = "HS5005"
	External        Code = "HS5006"
	Sound           Code = "HS5007"
	Saving          Code = "HS5008"
	UpdateNetwork   Code = "HS6001"
	UpdateIntegrity Code = "HS6002"
	UpdateDisk      Code = "HS6003"
	UpdateBusy      Code = "HS6004"
	UpdateManual    Code = "HS6005"
	DiskFull        Code = "HS9001"
	Access          Code = "HS9002"
	NotFound        Code = "HS9003"
	InUse           Code = "HS9004"
	Other           Code = "HS9999"
)

type issue struct {
	code  Code
	cause error
}

func (e *issue) Error() string { return e.cause.Error() }
func (e *issue) Unwrap() error { return e.cause }

func With(code Code, err error) error {
	if err == nil {
		return nil
	}
	return &issue{code, err}
}
func New(code Code, text string) error { return With(code, errors.New(text)) }
func Errorf(code Code, format string, args ...any) error {
	return With(code, fmt.Errorf(format, args...))
}

func Of(err error, fallback Code) Code {
	var e *issue
	var dns *net.DNSError
	var network net.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &e):
		return e.code
	case errors.As(err, &dns):
		return DNS
	case errors.As(err, &network) && network.Timeout():
		return Timeout
	case errors.Is(err, fs.ErrPermission):
		return Access
	case errors.Is(err, fs.ErrNotExist):
		return NotFound
	case errors.Is(err, fs.ErrExist):
		return Exists
	}
	if c := systemCode(err); c != "" {
		return c
	}
	if fallback == "" {
		return Other
	}
	return fallback
}

func (c Code) Text(message string) string {
	if c == "" {
		return message
	}
	return string(c) + " · " + message
}

type Entry struct {
	Code          Code
	Title, Advice string
}

// The linked Markdown reference is the offline guide too. No network,
// logging, credentials or user-supplied exception text are needed.
//
//go:embed README.md
var guide string

var entries = parseGuide()

func parseGuide() []Entry {
	var list []Entry
	for line := range strings.Lines(guide) {
		fields := strings.Split(strings.TrimSpace(line), "|")
		if len(fields) != 5 {
			continue
		}
		code := strings.TrimSpace(fields[1])
		if !(len(code) == 6 && strings.HasPrefix(code, "HS") || len(code) == 4 && code[0] >= '0' && code[0] <= '9') {
			continue
		}
		list = append(list, Entry{Code(code), strings.TrimSpace(fields[2]), strings.TrimSpace(fields[3])})
	}
	return list
}

func Search(query string) []Entry {
	q := strings.ToLower(strings.TrimSpace(query))
	var results []Entry
	for _, e := range entries {
		code := strings.ToLower(string(e.Code))
		if q == code {
			return []Entry{e}
		}
		if strings.Contains(code, q) || strings.Contains(strings.ToLower(e.Title+" "+e.Advice), q) {
			results = append(results, e)
		}
	}
	return results
}

func Lookup(code Code) (Entry, bool) {
	for _, e := range entries {
		if e.Code == code {
			return e, true
		}
	}
	return Entry{}, false
}
