// Keep the authored MSI wizard. Only acknowledge the OK-only owner warning
// on a rollback backup while Windows Installer is removing those backups.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <msiquery.h>
#include <atomic>

static std::atomic_bool removingBackups{false};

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
    return ERROR_SUCCESS; // leave the internal UI level unchanged
}

extern "C" __declspec(dllexport) INT __stdcall EmbeddedUIHandler(UINT type, MSIHANDLE record) {
    const UINT message = type & 0xff000000;
    if (message == INSTALLMESSAGE_ACTIONSTART) {
        wchar_t action[64]{};
        DWORD size = ARRAYSIZE(action);
        removingBackups = record && MsiRecordGetStringW(record, 1, action, &size) == ERROR_SUCCESS &&
                          !wcscmp(action, L"RollbackCleanup");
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
    return ERROR_SUCCESS;
}
