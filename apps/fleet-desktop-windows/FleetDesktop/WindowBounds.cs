using System;

namespace FleetDesktop;

/// <summary>
/// A window rectangle in device-independent pixels. Not WPF's <c>Rect</c>, so the tests, which target plain net10.0, can use it.
/// </summary>
internal readonly record struct WindowBounds(double Left, double Top, double Width, double Height)
{
    public double Right => Left + Width;
    public double Bottom => Top + Height;

    /// <summary>
    /// Shrinks and moves a saved window so it fits the work area of its display. One saved at a lower display scale or on a bigger screen
    /// would otherwise come back running off the right and bottom of the screen. <paramref name="frame"/> is the resize border on the left,
    /// right, and bottom. All of it but a thin edge is invisible, and a window snapped to an edge extends about that far past the work
    /// area, so allowing for it keeps that window where the user put it.
    /// </summary>
    public WindowBounds FitTo(WindowBounds workArea, double frame, double minWidth, double minHeight)
    {
        var area = new WindowBounds(workArea.Left - frame, workArea.Top, workArea.Width + 2 * frame, workArea.Height + frame);
        var width = Math.Max(Math.Min(Width, area.Width), minWidth);
        var height = Math.Max(Math.Min(Height, area.Height), minHeight);
        // Math.Max last: if the minimum size is bigger than the work area, the top-left corner, and so the title bar, stays on screen.
        var left = Math.Max(Math.Min(Left, area.Right - width), area.Left);
        var top = Math.Max(Math.Min(Top, area.Bottom - height), area.Top);
        return new WindowBounds(left, top, width, height);
    }
}
