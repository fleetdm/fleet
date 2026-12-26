using System;
using System.Globalization;
using System.Runtime.InteropServices;
using System.Windows;
using Microsoft.Win32;
using static FleetDesktop.NativeMethods;

namespace FleetDesktop;

/// <summary>
/// Remembers the main window's position and size between launches, the Windows equivalent of the macOS app's frame autosave. Stored per
/// user in HKCU.
/// </summary>
internal static class WindowPlacement
{
    private const string KeyPath = @"Software\FleetDM\FleetDesktop\Window";

    /// <summary>
    /// The macOS app's first-launch size: the XAML size, but at most 80% of the screen's work area. A fixed 1100x750 doesn't fit a
    /// 1920x1080 display at 150%, and centering it pushes the title bar off the top of the screen.
    /// </summary>
    public static void FitDefaultSize(Window window)
    {
        var workArea = SystemParameters.WorkArea;
        window.Width = Math.Min(window.Width, workArea.Width * 0.8);
        window.Height = Math.Min(window.Height, workArea.Height * 0.8);
    }

    public static void Restore(Window window)
    {
        try
        {
            using var key = Registry.CurrentUser.OpenSubKey(KeyPath);
            if (key == null) return;
            if (!TryRead(key, "Left", out var left) || !TryRead(key, "Top", out var top) ||
                !TryRead(key, "Width", out var width) || !TryRead(key, "Height", out var height))
            {
                return;
            }

            // Only restore onto a display that still exists — a window saved on a detached external monitor would otherwise come
            // back off-screen.
            var saved = new Rect(left, top, width, height);
            var screen = new Rect(
                SystemParameters.VirtualScreenLeft, SystemParameters.VirtualScreenTop,
                SystemParameters.VirtualScreenWidth, SystemParameters.VirtualScreenHeight);
            var visible = Rect.Intersect(saved, screen);
            if (visible.IsEmpty || visible.Width < 100 || visible.Height < 100) return;

            // SystemParameters measures in DIPs at the system DPI, so that's the scale for converting to and from pixels here.
            var dpi = GetDpiForSystem();
            var scale = dpi / 96.0;
            var frame = (GetSystemMetricsForDpi(SM_CXSIZEFRAME, dpi) + GetSystemMetricsForDpi(SM_CXPADDEDBORDER, dpi)) / scale;
            var fitted = new WindowBounds(left, top, width, height).FitTo(WorkAreaOf(saved, scale), frame, window.MinWidth, window.MinHeight);

            window.WindowStartupLocation = WindowStartupLocation.Manual;
            window.Left = fitted.Left;
            window.Top = fitted.Top;
            window.Width = fitted.Width;
            window.Height = fitted.Height;
        }
        catch
        {
            // Fall back to the default centered placement.
        }
    }

    /// <summary>Work area, in DIPs, of the display that holds most of <paramref name="bounds"/>.</summary>
    private static WindowBounds WorkAreaOf(Rect bounds, double scale)
    {
        var pixels = new RECT
        {
            Left = (int)Math.Round(bounds.Left * scale),
            Top = (int)Math.Round(bounds.Top * scale),
            Right = (int)Math.Round(bounds.Right * scale),
            Bottom = (int)Math.Round(bounds.Bottom * scale),
        };
        var info = new MONITORINFO { cbSize = Marshal.SizeOf<MONITORINFO>() };
        if (!GetMonitorInfoW(MonitorFromRect(ref pixels, MONITOR_DEFAULTTONEAREST), ref info))
        {
            var primary = SystemParameters.WorkArea;
            return new WindowBounds(primary.Left, primary.Top, primary.Width, primary.Height);
        }
        var work = info.rcWork;
        return new WindowBounds(work.Left / scale, work.Top / scale, work.Width / scale, work.Height / scale);
    }

    public static void Save(Window window)
    {
        try
        {
            // RestoreBounds holds the normal-state rect even while maximized/minimized.
            var bounds = window.WindowState == WindowState.Normal
                ? new Rect(window.Left, window.Top, window.ActualWidth, window.ActualHeight)
                : window.RestoreBounds;
            if (bounds.IsEmpty || bounds.Width <= 0 || bounds.Height <= 0) return;

            using var key = Registry.CurrentUser.CreateSubKey(KeyPath);
            if (key == null) return;
            key.SetValue("Left", bounds.Left.ToString(CultureInfo.InvariantCulture));
            key.SetValue("Top", bounds.Top.ToString(CultureInfo.InvariantCulture));
            key.SetValue("Width", bounds.Width.ToString(CultureInfo.InvariantCulture));
            key.SetValue("Height", bounds.Height.ToString(CultureInfo.InvariantCulture));
        }
        catch
        {
            // Best-effort.
        }
    }

    private static bool TryRead(RegistryKey key, string name, out double value)
    {
        value = 0;
        return key.GetValue(name) is string s &&
               double.TryParse(s, NumberStyles.Float, CultureInfo.InvariantCulture, out value) &&
               double.IsFinite(value);
    }
}
