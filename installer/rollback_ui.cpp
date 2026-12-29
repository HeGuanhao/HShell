// Keep the authored MSI wizard. Only acknowledge the OK-only owner warning
// on a rollback backup while Windows Installer is removing those backups.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <commctrl.h>
#include <msiquery.h>
#include <atomic>

static std::atomic_bool removingBackups{false};
static std::atomic_bool preparing{false};

// Only animate the full-UI progress page owned by this installer. MSI creates
// the dialog on a separate thread. If the host uses another control or UI,
// leave it alone: the authored status text and SetProgress still work.
static bool marquee(bool start) {
    HWND dlg = FindWindowW(L"MsiDialogCloseClass", L"HShell 安装进度");
    DWORD pid = 0;
    if (!dlg || !GetWindowThreadProcessId(dlg, &pid) || pid != GetCurrentProcessId()) return false;
    HWND bar = FindWindowExW(dlg, nullptr, PROGRESS_CLASSW, nullptr);
    if (!bar || !GetWindowThreadProcessId(bar, &pid) || pid != GetCurrentProcessId()) return false;
    const LONG style = GetWindowLongW(bar, GWL_STYLE);
    if (!style) return false;
    auto send = [bar](UINT msg, WPARAM w, LPARAM l) {
        return SendMessageTimeoutW(bar, msg, w, l, SMTO_ABORTIFHUNG | SMTO_ERRORONEXIT, 500, nullptr) != 0;
    };
    if (start) {
        // MSI starts at 0..0, which also hides a native marquee. Only
        // provide a drawing range until MSI supplies its own tick count.
        if (!send(PBM_SETRANGE32, 0, 100) ||
            !SetWindowLongW(bar, GWL_STYLE, style | PBS_MARQUEE)) return false;
    }
    const bool sent = send(PBM_SETMARQUEE, start, 35);
    if (!start || !sent) SetWindowLongW(bar, GWL_STYLE, style & ~PBS_MARQUEE);
    return sent;
}

static bool rollbackBackup(LPCWSTR path) {
    constexpr wchar_t prefix[] = L":\\Config.Msi\\";
    if (!((path[0] >= L'A' && path[0] <= L'Z') || (path[0] >= L'a' && path[0] <= L'z')) ||
        _wcsnicmp(path+1, prefix, ARRAYSIZE(prefix)-1)) return false;
    const wchar_t* name = path + ARRAYSIZE(prefix);
    size_t digits = wcsspn(name, L"0123456789abcdefABCDEF");
    return digits > 0 && digits <= 8 && !_wcsicmp(name+digits, L".rbf");
}

extern "C" __declspec(dllexport) UINT __stdcall InitializeEmbeddedUI(MSIHANDLE, LPCWSTR, LPDWORD) {
    removingBackups = false;
    preparing = false;
    return ERROR_SUCCESS; // leave the internal UI level unchanged
}

extern "C" __declspec(dllexport) INT __stdcall EmbeddedUIHandler(UINT type, MSIHANDLE record) {
    const UINT message = type & 0xff000000;
    if (message == INSTALLMESSAGE_PROGRESS && record) {
        // A script-generation estimate is not the actual execution range.
        // Restore the ordinary control before MSI delivers the first real
        // reset, tick or action-data increment (also covers rollback).
        const int kind = MsiRecordGetInteger(record, 1);
        if (!preparing && kind == 0 && MsiRecordGetInteger(record, 4) == 1) {
            // Some hosts deliver the first reset before ExecuteAction.
            preparing = marquee(true);
        } else if (preparing && ((kind == 0 && MsiRecordGetInteger(record, 4) == 0) ||
                   (kind == 1 && MsiRecordGetInteger(record, 3) == 1) ||
                   (kind == 2 && MsiRecordGetInteger(record, 2) > 0))) {
            marquee(false);
            preparing = false;
        }
        return 0;
    }
    if (message == INSTALLMESSAGE_ACTIONSTART) {
        wchar_t action[64]{};
        DWORD size = ARRAYSIZE(action);
        const bool valid = record && MsiRecordGetStringW(record, 1, action, &size) == ERROR_SUCCESS;
        removingBackups = valid && !wcscmp(action, L"RollbackCleanup");
        if (valid && !preparing && !wcscmp(action, L"ExecuteAction")) preparing = marquee(true);
        return 0;
    }
    // Returning zero passes the original record to MSI, including all
    // failures, retry/cancel prompts and errors on application or data files.
    if (!removingBackups || !record || (message != INSTALLMESSAGE_ERROR && message != INSTALLMESSAGE_WARNING) ||
        (type & MB_TYPEMASK) != MB_OK || MsiRecordGetInteger(record, 1) != 1926 ||
        MsiRecordGetInteger(record, 2) != ERROR_INVALID_OWNER) return 0;
    wchar_t path[MAX_PATH]{};
    DWORD size = ARRAYSIZE(path);
    return MsiRecordGetStringW(record, 3, path, &size) == ERROR_SUCCESS && rollbackBackup(path) ? IDOK : 0;
}

extern "C" __declspec(dllexport) UINT __stdcall ShutdownEmbeddedUI() {
    removingBackups = false;
    if (preparing.exchange(false)) marquee(false);
    return ERROR_SUCCESS;
}
