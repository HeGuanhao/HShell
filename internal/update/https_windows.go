package update

import (
	"context"
	"io"
	"net/url"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WinHTTP is built into Windows. Its DLL and proxy configuration are only
// needed for signed update checks and downloads. All requests are synchronous on
// one background goroutine. Handles close on that same goroutine.
var (
	winhttp     = windows.NewLazySystemDLL("winhttp.dll")
	sessionOpen = winhttp.NewProc("WinHttpOpen")
	setTimeouts = winhttp.NewProc("WinHttpSetTimeouts")
	connect     = winhttp.NewProc("WinHttpConnect")
	openRequest = winhttp.NewProc("WinHttpOpenRequest")
	setOption   = winhttp.NewProc("WinHttpSetOption")
	sendRequest = winhttp.NewProc("WinHttpSendRequest")
	receive     = winhttp.NewProc("WinHttpReceiveResponse")
	headers     = winhttp.NewProc("WinHttpQueryHeaders")
	readData    = winhttp.NewProc("WinHttpReadData")
	closeHandle = winhttp.NewProc("WinHttpCloseHandle")
)

const (
	autoProxy                = 4
	httpsRefresh             = 0x00800000 | 0x100
	disableFeatures          = 63
	noCookiesRedirectsOrAuth = 1 | 2 | 4
	statusNumber             = 19 | 0x20000000
	location                 = 33
)

func allowed(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Path == "" || !strings.HasPrefix(u.Path, "/") {
		return false
	}
	switch u.Host {
	case "github.com", "api.github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
		return true
	}
	return false
}

type response struct {
	ctx                          context.Context
	session, connection, request uintptr
}

func (r *response) Close() error {
	for _, h := range []uintptr{r.request, r.connection, r.session} {
		if h != 0 {
			closeHandle.Call(h)
		}
	}
	r.request, r.connection, r.session = 0, 0, 0
	return nil
}

func (r *response) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	var n uint32
	if ok, _, _ := readData.Call(r.request, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&n))); ok == 0 {
		return 0, ErrNetwork
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}

func openHTTPS(ctx context.Context, raw string) (io.ReadCloser, error) {
	u, e := url.Parse(raw)
	if e != nil {
		return nil, ErrIntegrity
	}
	for range 6 {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if !allowed(u) {
			return nil, ErrIntegrity
		}
		r := &response{ctx: ctx}
		next, err := r.open(u)
		if err == nil && next == nil {
			return r, nil
		}
		r.Close()
		if err != nil {
			return nil, err
		}
		u = next
	}
	return nil, ErrNetwork
}
func utf(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func (r *response) open(u *url.URL) (*url.URL, error) {
	r.session, _, _ = sessionOpen.Call(uintptr(unsafe.Pointer(utf("HShell Update"))), autoProxy, 0, 0, 0)
	if r.session == 0 {
		return nil, ErrNetwork
	}
	if ok, _, _ := setTimeouts.Call(r.session, 6500, 8500, 10000, 20000); ok == 0 {
		return nil, ErrNetwork
	}
	r.connection, _, _ = connect.Call(r.session, uintptr(unsafe.Pointer(utf(u.Host))), 443, 0)
	if r.connection == 0 {
		return nil, ErrNetwork
	}
	path, err := windows.UTF16PtrFromString(u.RequestURI())
	if err != nil {
		return nil, ErrIntegrity
	}
	r.request, _, _ = openRequest.Call(r.connection, uintptr(unsafe.Pointer(utf("GET"))), uintptr(unsafe.Pointer(path)), 0, 0, 0, httpsRefresh)
	if r.request == 0 {
		return nil, ErrNetwork
	}
	disable := uint32(noCookiesRedirectsOrAuth)
	if ok, _, _ := setOption.Call(r.request, disableFeatures, uintptr(unsafe.Pointer(&disable)), 4); ok == 0 {
		return nil, ErrNetwork
	}
	accept := "application/octet-stream"
	if u.Host == "api.github.com" && !strings.Contains(u.Path, "/releases/assets/") {
		accept = "application/vnd.github+json"
	}
	h := utf("Accept: " + accept + "\r\nCache-Control: no-cache\r\n")
	if ok, _, _ := sendRequest.Call(r.request, uintptr(unsafe.Pointer(h)), 0xffffffff, 0, 0, 0, 0); ok == 0 {
		return nil, ErrNetwork
	}
	if ok, _, _ := receive.Call(r.request, 0); ok == 0 {
		return nil, ErrNetwork
	}
	var status uint32
	size := uint32(4)
	if ok, _, _ := headers.Call(r.request, statusNumber, 0, uintptr(unsafe.Pointer(&status)), uintptr(unsafe.Pointer(&size)), 0); ok == 0 {
		return nil, ErrNetwork
	}
	switch status {
	case 200:
		return nil, nil
	case 301, 302, 303, 307, 308:
		var loc [8192]uint16
		size = uint32(unsafe.Sizeof(loc))
		if ok, _, _ := headers.Call(r.request, location, 0, uintptr(unsafe.Pointer(&loc[0])), uintptr(unsafe.Pointer(&size)), 0); ok == 0 {
			return nil, ErrNetwork
		}
		next, e := u.Parse(windows.UTF16ToString(loc[:]))
		if e != nil || !allowed(next) {
			return nil, ErrIntegrity
		}
		return next, nil
	}
	return nil, ErrNetwork
}
