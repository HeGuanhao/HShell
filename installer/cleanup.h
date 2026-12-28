// Included by actions.cpp. Only a normal, full uninstall reaches this code.
// Plan exact files in MSI's RemoveFile table so rollback remains available.
// No shell commands, recursive deletion or wildcard removal rules.
namespace cleanup {
static const char markerText[] = "HShell:data:v1\n";
static const wchar_t markerName[] = L".hshell-data";

static bool markerMatches(LPCWSTR path) {
    HANDLE f = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, nullptr,
                           OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT, nullptr);
    if (f == INVALID_HANDLE_VALUE) return false;
    char contents[sizeof(markerText)]{};
    DWORD count = 0;
    bool ok = ReadFile(f, contents, sizeof(contents), &count, nullptr) &&
              count == sizeof(markerText)-1 && !memcmp(contents, markerText, count);
    CloseHandle(f);
    return ok;
}

static bool token(LPCWSTR text, size_t n) {
    for (size_t i = 0; i < n; ++i) {
        auto ch = text[i];
        if (!(ch >= L'A' && ch <= L'Z') && !(ch >= L'2' && ch <= L'7')) return false;
    }
    return true;
}

enum Kind { Data, Logs, Transfers, Updates, Crashes };

static bool managed(Kind kind, LPCWSTR name) {
    const size_t n = wcslen(name);
    if (kind == Crashes) {
        // crash-YYYYMMDD-HHMMSS-PPPPPPPPPP.tmp becomes .log on next launch.
        if (n != 36 || wcsncmp(name, L"crash-", 6) ||
            (wcscmp(name+32, L".tmp") && wcscmp(name+32, L".log"))) return false;
        for (size_t i = 6; i < 32; ++i) {
            if (i == 14 || i == 21) {
                if (name[i] != L'-') return false;
            } else if (name[i] < L'0' || name[i] > L'9') return false;
        }
        return true;
    }
    if (kind != Updates && n == 38 && !wcsncmp(name, L".hshell-", 8) &&
        token(name+8, 26) && !wcscmp(name+34, L".tmp")) return true;
    if (kind == Data) {
        return !wcscmp(name, markerName) || !wcscmp(name, L"connections.json") ||
               !wcscmp(name, L"settings.json") || !wcscmp(name, L"workspace.json");
    }
    if (kind == Logs) {
        return n == 16 && !wcsncmp(name, L"terminal-", 9) && name[9] >= L'0' && name[9] <= L'4' &&
               name[10] >= L'0' && name[10] <= (name[9] == L'4' ? L'7' : L'9') && !wcscmp(name+11, L".json");
    }
    if (kind == Transfers) return n == 31 && token(name, 26) && !wcscmp(name+26, L".json");
    return (n == 37 || n == 42) && !wcsncmp(name, L"hshell-", 7) && token(name+7, 26) &&
           (!wcscmp(name+33, L".msi") || !wcscmp(name+33, L".msi.json"));
}

static bool addRow(MSIHANDLE view, unsigned& index, LPCWSTR property, LPCWSTR leaf) {
    wchar_t key[32]{};
    if (FAILED(StringCchPrintfW(key, ARRAYSIZE(key), L"HSRemove%u", ++index))) return false;
    PMSIHANDLE record = MsiCreateRecord(5);
    return record && MsiRecordSetStringW(record, 1, key) == ERROR_SUCCESS &&
           MsiRecordSetStringW(record, 2, L"Application") == ERROR_SUCCESS &&
           (!leaf || MsiRecordSetStringW(record, 3, leaf) == ERROR_SUCCESS) &&
           MsiRecordSetStringW(record, 4, property) == ERROR_SUCCESS &&
           MsiRecordSetInteger(record, 5, msidbRemoveFileInstallModeOnRemove) == ERROR_SUCCESS &&
           MsiViewModify(view, MSIMODIFY_INSERT_TEMPORARY, record) == ERROR_SUCCESS;
}

static bool directory(MSIHANDLE session, MSIHANDLE view, unsigned& index,
                      LPCWSTR root, LPCWSTR sub, LPCWSTR property, Kind kind) {
    wchar_t path[MAX_PATH]{};
    if (!PathCombineW(path, root, sub)) return false;
    DWORD attr = GetFileAttributesW(path);
    if (attr == INVALID_FILE_ATTRIBUTES) {
        DWORD err = GetLastError();
        return err == ERROR_PATH_NOT_FOUND || err == ERROR_FILE_NOT_FOUND;
    }
    if (!(attr & FILE_ATTRIBUTE_DIRECTORY) || (attr & FILE_ATTRIBUTE_REPARSE_POINT)) return false;
    if (!PathAddBackslashW(path) || MsiSetPropertyW(session, property, path) != ERROR_SUCCESS ||
        !PathAppendW(path, L"*")) return false;
    WIN32_FIND_DATAW item{};
    HANDLE search = FindFirstFileW(path, &item);
    if (search == INVALID_HANDLE_VALUE) return GetLastError() == ERROR_FILE_NOT_FOUND;
    bool ok = true;
    do {
        if ((item.dwFileAttributes & (FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT)) ||
            !managed(kind, item.cFileName)) continue;
        if (!addRow(view, index, property, item.cFileName)) { ok = false; break; }
    } while (FindNextFileW(search, &item));
    ok = ok && GetLastError() == ERROR_NO_MORE_FILES;
    FindClose(search);
    return ok && addRow(view, index, property, nullptr); // remove only if empty
}

static UINT plan(MSIHANDLE session) {
    wchar_t code[50]{}, path[MAX_PATH]{}, target[MAX_PATH]{}, data[MAX_PATH]{}, marker[MAX_PATH]{};
    DWORD len = ARRAYSIZE(path);
    // Resolve the registered product, never a command-line purge path.
    if (!get(session, L"ProductCode", code) || !get(session, folder, target) ||
        MsiGetProductInfoW(code, INSTALLPROPERTY_INSTALLLOCATION, path, &len) != ERROR_SUCCESS ||
        !len || lstrcmpiW(target, path) || PathIsRelativeW(path) || PathIsUNCW(path)) return ERROR_INSTALL_FAILURE;
    PathRemoveBackslashW(path);
    if (lstrcmpiW(PathFindFileNameW(path), L"HShell") || !PathCombineW(data, path, L"data") ||
        !PathCombineW(marker, data, markerName)) return ERROR_INSTALL_FAILURE;
    if (!exists(path) || !exists(data)) return ERROR_SUCCESS;
    if ((GetFileAttributesW(path) | GetFileAttributesW(data)) & FILE_ATTRIBUTE_REPARSE_POINT) return ERROR_INSTALL_FAILURE;
    // Without our application's marker, a directory with this name is not ours.
    if (!exists(marker)) return ERROR_SUCCESS;
    if (!markerMatches(marker)) return ERROR_INSTALL_FAILURE;
    wchar_t level[8]{};
    if (!enabled(session, L"HSREMOVEACCEPTED") && get(session, L"UILevel", level) && _wtoi(level) >= 3) {
        PMSIHANDLE message = MsiCreateRecord(0);
        MsiRecordSetStringW(message, 0, L"卸载 HShell 会删除本次安装中保存的连接、密码、设置、工作区、日志和传输断点。\n"
                            L"旧版原始备份、外部私钥和下载的文件不受影响。\n\n确定卸载并删除这些配置吗？");
        auto flags = static_cast<INSTALLMESSAGE>(INSTALLMESSAGE_USER | MB_YESNO | MB_ICONWARNING | MB_DEFBUTTON2);
        if (MsiProcessMessage(session, flags, message) != IDYES) return ERROR_INSTALL_USEREXIT;
    }
    PMSIHANDLE db = MsiGetActiveDatabase(session);
    PMSIHANDLE view;
    if (!db || MsiDatabaseOpenViewW(db, L"SELECT * FROM `RemoveFile`", &view) != ERROR_SUCCESS ||
        MsiViewExecute(view, 0) != ERROR_SUCCESS) return ERROR_INSTALL_FAILURE;
    unsigned index = 0;
    bool ok = directory(session, view, index, data, L"logs", L"HsLogs", Logs) &&
              directory(session, view, index, data, L"crashes", L"HsCrashes", Crashes) &&
              directory(session, view, index, data, L"transfers", L"HsTransfers", Transfers) &&
              directory(session, view, index, data, L"updates", L"HsUpdates", Updates) &&
              directory(session, view, index, path, L"data", L"HsData", Data);
    MsiViewClose(view);
    return ok ? ERROR_SUCCESS : ERROR_INSTALL_FAILURE;
}
}

extern "C" __declspec(dllexport) UINT __stdcall PlanRemoval(MSIHANDLE session) {
    UINT result = cleanup::plan(session);
    if (result == ERROR_INSTALL_FAILURE) {
        PMSIHANDLE message = MsiCreateRecord(0);
        MsiRecordSetStringW(message, 0, L"HS1013 · 无法确认 HShell 数据目录或读取清理清单。请检查安装路径、文件夹权限和 data\\.hshell-data 标记。已停止卸载。");
        MsiProcessMessage(session, INSTALLMESSAGE_ERROR, message);
    }
    return result;
}
