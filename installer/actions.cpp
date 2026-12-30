// UI and read-only checks for the per-user Windows Installer package.
// Files, shortcuts, rollback and uninstall are managed by MSI, never by this DLL.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <msiquery.h>
#include <shobjidl.h>
#include <shlobj.h>
#include <shlwapi.h>
#include <strsafe.h>
#include <msidefs.h>

static const wchar_t* const folder = L"INSTALLFOLDER";
static const wchar_t* const appMutex = L"Local\\HShell.3d9045c6-8ba2-4517-9bf3-098439fa80d3";
static const wchar_t* const badPath = L"HS1001 · 请选择当前用户可写的本地文件夹。";
static const wchar_t* const pickerError = L"HS1003 · 无法打开文件夹选择器，请直接填写安装路径。";

template<size_t N> static bool get(MSIHANDLE session, LPCWSTR key, wchar_t (&buf)[N]) {
    DWORD len = static_cast<DWORD>(N);
    return MsiGetPropertyW(session, key, buf, &len) == ERROR_SUCCESS && len != 0;
}

static bool enabled(MSIHANDLE session, LPCWSTR key) {
    wchar_t value[16]{};
    return get(session, key, value) && !lstrcmpW(value, L"1");
}

static bool exists(LPCWSTR path) {
    DWORD attr = GetFileAttributesW(path);
    if (attr != INVALID_FILE_ATTRIBUTES) return true;
    DWORD err = GetLastError();
    return err != ERROR_FILE_NOT_FOUND && err != ERROR_PATH_NOT_FOUND;
}

// Accept either the parent or an existing HShell directory. Always show
// exactly the same canonical destination in the edit control and in MSI.
static LPCWSTR setFolder(MSIHANDLE session, LPCWSTR selected, bool fromPicker = false) {
    wchar_t path[MAX_PATH]{};
    if (PathIsRelativeW(selected) || PathIsUNCW(selected)) return badPath;
    DWORD count = GetFullPathNameW(selected, ARRAYSIZE(path), path, nullptr);
    if (count < 3 || count >= ARRAYSIZE(path) || path[1] != L':' || path[2] != L'\\') return badPath;
    PathRemoveBackslashW(path);
    while (!lstrcmpiW(PathFindFileNameW(path), L"HShell")) {
        if (!PathRemoveFileSpecW(path)) return badPath;
    }
    if (!PathAppendW(path, L"HShell") || lstrlenW(path) > MAX_PATH-60 || !PathAddBackslashW(path)) {
        return L"HS1002 · 安装路径过长，请选择层级更浅的文件夹。";
    }
    // Publish the picker result as a UI event. Changing the MSI directory
    // from inside a custom action alone does not refresh an open PathEdit.
    UINT result = fromPicker ? MsiSetPropertyW(session, L"HSPicked", path)
                             : MsiSetTargetPathW(session, folder, path);
    if (result != ERROR_SUCCESS) return badPath;
    return nullptr;
}

static LPCWSTR choose(MSIHANDLE session) {
    IFileOpenDialog* dialog = nullptr;
    HRESULT hr = CoCreateInstance(CLSID_FileOpenDialog, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&dialog));
    if (FAILED(hr)) return pickerError;
    DWORD options = 0;
    dialog->GetOptions(&options);
    dialog->SetOptions(options | FOS_PICKFOLDERS | FOS_FORCEFILESYSTEM | FOS_PATHMUSTEXIST |
                      FOS_NOCHANGEDIR | FOS_DONTADDTORECENT);
    dialog->SetTitle(L"选择安装位置 · 将自动创建 HShell 文件夹");
    dialog->SetOkButtonLabel(L"选择文件夹");
    wchar_t previous[MAX_PATH]{};
    if (get(session, folder, previous)) {
        PathRemoveBackslashW(previous);
        if (!lstrcmpiW(PathFindFileNameW(previous), L"HShell")) PathRemoveFileSpecW(previous);
        IShellItem* start = nullptr;
        if (SUCCEEDED(SHCreateItemFromParsingName(previous, nullptr, IID_PPV_ARGS(&start)))) {
            dialog->SetFolder(start);
            start->Release();
        }
    }
    hr = dialog->Show(GetActiveWindow());
    LPCWSTR error = nullptr;
    if (SUCCEEDED(hr)) {
        IShellItem* item = nullptr;
        PWSTR selected = nullptr;
        hr = dialog->GetResult(&item);
        if (SUCCEEDED(hr)) {
            hr = item->GetDisplayName(SIGDN_FILESYSPATH, &selected);
            if (SUCCEEDED(hr)) error = setFolder(session, selected, true);
            CoTaskMemFree(selected);
            item->Release();
        }
    }
    dialog->Release();
    return FAILED(hr) && hr != HRESULT_FROM_WIN32(ERROR_CANCELLED) ? badPath : error;
}

extern "C" __declspec(dllexport) UINT __stdcall BrowseParent(MSIHANDLE session) {
    MsiSetPropertyW(session, L"HSPicked", L"");
    HRESULT hr = CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
    if (FAILED(hr)) return MsiSetPropertyW(session, L"HSProblem", pickerError);
    LPCWSTR error = choose(session);
    CoUninitialize();
    return MsiSetPropertyW(session, L"HSProblem", error ? error : L"");
}

// Read only the fixed header. Resolving a stale shortcut can contact its old
// target. A folder, reparse point, hard link or renamed user file is not ours.
static bool shellLink(LPCWSTR path) {
    HANDLE f = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING,
                           FILE_FLAG_OPEN_REPARSE_POINT, nullptr);
    if (f == INVALID_HANDLE_VALUE) return false;
    struct Header { DWORD size; CLSID classID; } h{};
    DWORD n = 0;
    BY_HANDLE_FILE_INFORMATION info{};
    bool ok = GetFileInformationByHandle(f, &info) && info.nNumberOfLinks == 1 &&
        !(info.dwFileAttributes & (FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT)) &&
        ReadFile(f, &h, sizeof(h), &n, nullptr) && n == sizeof(h) &&
        h.size == 0x4C && IsEqualCLSID(h.classID, CLSID_ShellLink);
    CloseHandle(f);
    return ok;
}

// A desktop link may have been created manually after the previous install.
// Detect it before component costing. Never infer permission to auto-start.
extern "C" __declspec(dllexport) UINT __stdcall DetectDesktop(MSIHANDLE session) {
    wchar_t path[MAX_PATH]{};
    if (SUCCEEDED(SHGetFolderPathW(nullptr, CSIDL_DESKTOPDIRECTORY, nullptr, SHGFP_TYPE_CURRENT, path)) &&
        PathAppendW(path, L"HShell.lnk") && shellLink(path)) {
        return MsiSetPropertyW(session, L"HSDESKTOP", L"1");
    }
    return ERROR_SUCCESS;
}

static LPCWSTR checkLinks(MSIHANDLE session) {
    struct Link { LPCWSTR option, property, warning; };
    const Link links[] = {
        {L"HSDESKTOP", L"DesktopFolder", L"HS1008 · 无法安全更新桌面的 HShell.lnk，请检查文件类型和写入权限。"},
        {L"HSMENU", L"ProgramMenuFolder", L"HS1009 · 无法安全更新开始菜单的 HShell.lnk，请检查文件类型和写入权限。"},
        {L"HSSTARTUP", L"StartupFolder", L"HS1010 · 无法安全更新启动目录的 HShell.lnk，请检查文件类型和写入权限。"}
    };
    for (const auto& link: links) {
        if (!enabled(session, link.option)) continue;
        wchar_t path[MAX_PATH]{};
        if (!get(session, link.property, path) || !PathAppendW(path, L"HShell.lnk") ||
            (exists(path) && !shellLink(path))) return link.warning;
    }
    return nullptr;
}

static LPCWSTR check(MSIHANDLE session) {
    // The client starts msiexec after its message loop has closed. Give
    // only that handoff a bounded wait for final log and mutex teardown.
    wchar_t mode[16]{};
    if (get(session, L"HSAPPUPDATE", mode)) {
        for (int i = 0; i < 50; ++i) {
            HANDLE closing = OpenMutexW(SYNCHRONIZE, FALSE, appMutex);
            if (!closing) break;
            CloseHandle(closing);
            Sleep(100);
        }
    }
    HANDLE mutex = OpenMutexW(SYNCHRONIZE, FALSE, appMutex);
    if (mutex || GetLastError() == ERROR_ACCESS_DENIED) {
        if (mutex) CloseHandle(mutex);
        return L"HS1004 · HShell 仍在运行。请先保存工作，等待传输完成，再从系统托盘退出 HShell。";
    }
    wchar_t value[MAX_PATH]{};
    if (get(session, L"Installed", value)) {
        return get(session, L"REINSTALL", value) ? checkLinks(session) : nullptr;
    }
    wchar_t path[MAX_PATH]{};
    if (!get(session, folder, path)) return badPath;
    LPCWSTR error = setFolder(session, path);
    if (error) return error;
    if (!get(session, folder, path)) return badPath;
    DWORD attr = GetFileAttributesW(path);
    if (attr != INVALID_FILE_ATTRIBUTES &&
        (!(attr & FILE_ATTRIBUTE_DIRECTORY) || (attr & FILE_ATTRIBUTE_REPARSE_POINT))) return badPath;
    bool upgrading = get(session, L"WIX_UPGRADE_DETECTED", value);
    if (upgrading && (!get(session, L"HSOLDDIR", value) || lstrcmpiW(value, path))) {
        return L"HS1005 · 升级时请沿用已安装的位置，以便继续使用原来的 data 文件夹。";
    }
    if (!upgrading) {
        wchar_t exe[MAX_PATH]{};
        if (!PathCombineW(exe, path, L"HShell.exe")) return badPath;
        if (exists(exe)) return L"HS1006 · 此处已有独立的 HShell.exe。为保留旧版，请移走旧程序，或选择其他位置。";
    }
    wchar_t data[MAX_PATH]{};
    if (!PathCombineW(data, path, L"data")) return badPath;
    attr = GetFileAttributesW(data);
    if (attr != INVALID_FILE_ATTRIBUTES &&
        (!(attr & FILE_ATTRIBUTE_DIRECTORY) || (attr & FILE_ATTRIBUTE_REPARSE_POINT))) {
        return L"HS1007 · 安装位置中的 data 不是普通文件夹。请选择其他位置。";
    }
    return checkLinks(session);
}

extern "C" __declspec(dllexport) UINT __stdcall CheckSelection(MSIHANDLE session) {
    LPCWSTR error = check(session);
    return MsiSetPropertyW(session, L"HSProblem", error ? error : L"");
}

// Also enforce the checks for /qn, upgrade, repair and Settings uninstall.
extern "C" __declspec(dllexport) UINT __stdcall CheckExecution(MSIHANDLE session) {
    LPCWSTR error = check(session);
    if (!error) return ERROR_SUCCESS;
    MSIHANDLE record = MsiCreateRecord(0);
    MsiRecordSetStringW(record, 0, error);
    MsiProcessMessage(session, INSTALLMESSAGE_ERROR, record);
    MsiCloseHandle(record);
    return ERROR_INSTALL_FAILURE;
}

#include "cleanup.h"
