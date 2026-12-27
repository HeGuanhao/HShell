package diag

import (
	"errors"
	"golang.org/x/sys/windows"
)

func systemCode(err error) Code {
	switch {
	case errors.Is(err, windows.ERROR_DISK_FULL), errors.Is(err, windows.ERROR_HANDLE_DISK_FULL):
		return DiskFull
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return InUse
	case errors.Is(err, windows.WSAECONNREFUSED):
		return Refused
	case errors.Is(err, windows.WSAECONNRESET), errors.Is(err, windows.WSAECONNABORTED):
		return Disconnected
	case errors.Is(err, windows.WSAETIMEDOUT):
		return Timeout
	}
	return ""
}
