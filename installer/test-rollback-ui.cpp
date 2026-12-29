// Exercise the exported handler with real, local MSI records. No product is
// opened or installed and no native dialogs are displayed by this test.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <commctrl.h>
#include <msiquery.h>
#include <cassert>
#include <initializer_list>

extern "C" __declspec(dllimport) UINT __stdcall InitializeEmbeddedUI(MSIHANDLE, LPCWSTR, LPDWORD);
extern "C" __declspec(dllimport) INT __stdcall EmbeddedUIHandler(UINT, MSIHANDLE);
extern "C" __declspec(dllimport) UINT __stdcall ShutdownEmbeddedUI();

static void action(LPCWSTR name) {
    PMSIHANDLE record = MsiCreateRecord(3);
    assert(MsiRecordSetStringW(record, 1, name) == ERROR_SUCCESS);
    assert(EmbeddedUIHandler(INSTALLMESSAGE_ACTIONSTART, record) == 0);
}

static int response(LPCWSTR path, UINT type = INSTALLMESSAGE_ERROR, int code = 1926, int system = 1307) {
    PMSIHANDLE record = MsiCreateRecord(3);
    assert(MsiRecordSetInteger(record, 1, code) == ERROR_SUCCESS);
    assert(MsiRecordSetInteger(record, 2, system) == ERROR_SUCCESS);
    assert(MsiRecordSetStringW(record, 3, path) == ERROR_SUCCESS);
    return EmbeddedUIHandler(type, record);
}

// Keep the test window hidden. Exercise the same native control and MSI
// records used when the service hands off from preparation to execution.
static void progressPage() {
    INITCOMMONCONTROLSEX controls{sizeof(controls), ICC_PROGRESS_CLASS};
    assert(InitCommonControlsEx(&controls));
    WNDCLASSW page{};
    page.hInstance = GetModuleHandleW(nullptr);
    page.lpfnWndProc = DefWindowProcW;
    page.lpszClassName = L"MsiDialogCloseClass";
    assert(RegisterClassW(&page));
    HWND dlg = CreateWindowW(page.lpszClassName, L"HShell 安装进度", WS_POPUP,
                             0, 0, 320, 100, nullptr, nullptr, page.hInstance, nullptr);
    assert(dlg);
    HWND bar = CreateWindowW(PROGRESS_CLASSW, nullptr, WS_CHILD | WS_DISABLED,
                             0, 0, 300, 12, dlg, nullptr, page.hInstance, nullptr);
    assert(bar);
    SendMessageW(bar, PBM_SETRANGE32, 0, 0);
    action(L"ExecuteAction");
    assert(GetWindowLongW(bar, GWL_STYLE) & PBS_MARQUEE);
    PBRANGE range{};
    SendMessageW(bar, PBM_GETRANGE, FALSE, reinterpret_cast<LPARAM>(&range));
    assert(range.iHigh > range.iLow);
    PMSIHANDLE record = MsiCreateRecord(4);
    assert(MsiRecordSetInteger(record, 1, 0) == ERROR_SUCCESS);
    assert(MsiRecordSetInteger(record, 4, 1) == ERROR_SUCCESS);
    assert(EmbeddedUIHandler(INSTALLMESSAGE_PROGRESS, record) == 0);
    assert(GetWindowLongW(bar, GWL_STYLE) & PBS_MARQUEE);
    assert(MsiRecordSetInteger(record, 4, 0) == ERROR_SUCCESS);
    assert(EmbeddedUIHandler(INSTALLMESSAGE_PROGRESS, record) == 0);
    assert(!(GetWindowLongW(bar, GWL_STYLE) & PBS_MARQUEE));
    assert(DestroyWindow(dlg));
    assert(UnregisterClassW(page.lpszClassName, page.hInstance));
}

int main() {
    DWORD level = INSTALLUILEVEL_FULL;
    assert(InitializeEmbeddedUI(0, nullptr, &level) == ERROR_SUCCESS && level == INSTALLUILEVEL_FULL);
    progressPage();
    const auto backup = L"D:\\Config.Msi\\400da2c1.rbf";
    assert(!response(backup));
    action(L"InstallFiles");
    assert(!response(backup));
    action(L"RollbackCleanup");
    assert(response(backup) == IDOK);
    assert(response(L"c:\\CONFIG.MSI\\A54F.RBF", INSTALLMESSAGE_WARNING | MB_ICONWARNING) == IDOK);
    assert(!response(backup, INSTALLMESSAGE_ERROR | MB_OKCANCEL));
    assert(!response(backup, INSTALLMESSAGE_ERROR | MB_ABORTRETRYIGNORE));
    assert(!response(backup, INSTALLMESSAGE_FATALEXIT));
    assert(!response(backup, INSTALLMESSAGE_ERROR, 1926, ERROR_ACCESS_DENIED));
    assert(!response(backup, INSTALLMESSAGE_ERROR, 1303));
    assert(!EmbeddedUIHandler(INSTALLMESSAGE_ERROR, 0));
    for (auto other : {L"", L"D:\\HShell\\data\\settings.json", L"D:\\HShell\\HShell.exe",
                       L"D:\\other\\Config.Msi\\a.rbf", L"D:\\Config.Msi\\..\\a.rbf", L"D:\\Config.Msi\\a.rbs",
                       L"D:\\Config.Msi\\.rbf", L"D:\\Config.Msi\\other.rbf", L"D:\\Config.Msi\\a.rbf.bak",
                       L"\\\\server\\Config.Msi\\a.rbf", L"D:\\Config.Msi\\123456789.rbf"}) {
        assert(!response(other));
    }
    action(L"Rollback");
    assert(!response(backup));
    action(L"RollbackCleanup");
    assert(ShutdownEmbeddedUI() == ERROR_SUCCESS);
    assert(!response(backup));
}
