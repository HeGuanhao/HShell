// Test fixture only. Read the raw Unicode path, never resolve a stale link.
// WScript.Shell may substitute '?' for characters outside the active code page.
using System;
using System.IO;
using System.Runtime.InteropServices;
using System.Runtime.InteropServices.ComTypes;
using System.Text;

public sealed class SetupShortcut {
    [ComImport, Guid("000214F9-0000-0000-C000-000000000046"),
     InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IShellLinkW {
        void GetPath([Out, MarshalAs(UnmanagedType.LPWStr)] StringBuilder buf, int count, IntPtr data, uint flags);
        void GetIDList(out IntPtr ptr);
        void SetIDList(IntPtr ptr);
        void GetDescription(IntPtr buf, int count);
        void SetDescription(IntPtr value);
        void GetWorkingDirectory([Out, MarshalAs(UnmanagedType.LPWStr)] StringBuilder buf, int count);
        void SetWorkingDirectory([MarshalAs(UnmanagedType.LPWStr)] string value);
        void GetArguments([Out, MarshalAs(UnmanagedType.LPWStr)] StringBuilder buf, int count);
        void SetArguments([MarshalAs(UnmanagedType.LPWStr)] string value);
        void GetHotkey(out ushort key);
        void SetHotkey(ushort key);
        void GetShowCmd(out int show);
        void SetShowCmd(int show);
        void GetIconLocation(IntPtr buf, int count, out int index);
        void SetIconLocation(IntPtr value, int index);
        void SetRelativePath(IntPtr value, uint reserved);
        void Resolve(IntPtr parent, uint flags);
        void SetPath([MarshalAs(UnmanagedType.LPWStr)] string value);
    }

    static IShellLinkW NewLink() {
        var id = new Guid("00021401-0000-0000-C000-000000000046");
        return (IShellLinkW)Activator.CreateInstance(Type.GetTypeFromCLSID(id, true));
    }

    readonly string path;
    public string TargetPath = "", WorkingDirectory = "", Arguments = "";

    public SetupShortcut(string file) {
        path = Path.GetFullPath(file);
        if (!File.Exists(path)) return;
        var link = NewLink();
        try {
            ((IPersistFile)link).Load(path, 0);
            var buf = new StringBuilder(32768);
            link.GetPath(buf, buf.Capacity, IntPtr.Zero, 4); // SLGP_RAWPATH
            TargetPath = buf.ToString();
            buf.Clear();
            link.GetWorkingDirectory(buf, buf.Capacity);
            WorkingDirectory = buf.ToString();
            buf.Clear();
            link.GetArguments(buf, buf.Capacity);
            Arguments = buf.ToString();
        } finally { Marshal.FinalReleaseComObject(link); }
    }

    public void Save() {
        var link = NewLink();
        try {
            link.SetPath(TargetPath);
            link.SetWorkingDirectory(WorkingDirectory);
            link.SetArguments(Arguments);
            ((IPersistFile)link).Save(path, true);
        } finally { Marshal.FinalReleaseComObject(link); }
    }
}
