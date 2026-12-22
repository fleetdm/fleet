using System.Runtime.InteropServices;

// Every P/Invoke targets a system DLL: load them only from System32, never from the
// app's or the current directory.
[assembly: DefaultDllImportSearchPaths(DllImportSearchPath.System32)]
