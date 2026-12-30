using System;
using System.Globalization;
using System.Windows;
using System.Windows.Media;

namespace FleetDesktop;

/// <summary>
/// Renders a numbered overlay icon for the taskbar. Equivalent of macOS's <c>NSApp.dockTile.badgeLabel</c>: a red circle with the
/// failing-policy count, widening to a pill for two or more characters.
/// </summary>
internal static class TaskbarBadge
{
    private static readonly Color BadgeRed = Color.FromRgb(0xC4, 0x2B, 0x1C);

    // The badge is re-applied on every poll (so it survives an Explorer restart), but the count rarely changes — reuse the last image
    // rather than building a new one each minute. UI thread only.
    private static int _cachedCount = -1;
    private static ImageSource? _cached;

    public static ImageSource Create(int count)
    {
        if (count == _cachedCount && _cached != null) return _cached;
        _cached = Render(count);
        _cachedCount = count;
        return _cached;
    }

    // WPF rasterizes the overlay at the small-icon size (16 px at 100%, 48 px at 300%). It scales a larger image down to fill that, but
    // centers a smaller one at its own size, so a 16-unit badge came out a third of the size at 300%. Laid out in 16 units, drawn at 256.
    private const double RenderScale = 16;

    // A vector image, not a bitmap, so it stays sharp at every icon size.
    private static DrawingImage Render(int count)
    {
        const double size = 16;
        // Windows' own numeric badges stop at 99+. The overlay can't grow past the small-icon square the way the macOS Dock badge widens,
        // so a longer count becomes a full-width pill, which leaves room for larger digits than a circle would.
        var text = count > 99 ? "99+" : count.ToString(CultureInfo.InvariantCulture);
        var fontSize = text.Length < 3 ? 11.0 : 8.0;
        const double pillHeight = 13;
        Geometry shape = text.Length == 1
            ? new EllipseGeometry(new Point(size / 2, size / 2), size / 2, size / 2)
            : new RectangleGeometry(new Rect(0, (size - pillHeight) / 2, size, pillHeight), pillHeight / 2, pillHeight / 2);
        var typeface = new Typeface(new FontFamily("Segoe UI"),
            FontStyles.Normal, FontWeights.SemiBold, FontStretches.Normal);
        var ft = new FormattedText(text, CultureInfo.InvariantCulture,
            FlowDirection.LeftToRight, typeface, fontSize, Brushes.White, pixelsPerDip: 1.0);

        // Center on the digits themselves, not the font's line box.
        var glyphs = ft.BuildGeometry(new Point(0, 0));
        var ink = glyphs.Bounds;
        glyphs.Transform = new TranslateTransform(
            (size / 2) - (ink.Left + (ink.Width / 2)),
            (size / 2) - (ink.Top + (ink.Height / 2)));

        var drawing = new DrawingGroup();
        drawing.Children.Add(new GeometryDrawing(new SolidColorBrush(BadgeRed), null, shape));
        drawing.Children.Add(new GeometryDrawing(Brushes.White, null, glyphs));
        drawing.Transform = new ScaleTransform(RenderScale, RenderScale);

        var image = new DrawingImage(drawing);
        image.Freeze();
        return image;
    }
}
