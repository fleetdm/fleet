//! Where the view's page sits on screen, and the blurred background around it, as in Windows setup.

use windows::Win32::Foundation::RECT;

/// The page's size in pixels at 100% scaling, as in the design. Like Windows setup, it grows with scaling, not resolution.
const PAGE_SIZE: (f64, f64) = (1220.0, 770.0);
/// The smallest page, in pixels at 100% scaling, that Fleet's pages and IdP sign-in pages fit without scrolling sideways.
const PAGE_MIN: (f64, f64) = (1024.0, 680.0);
/// The least background around the page, in pixels at 100% scaling. A display too small for it shows the page full screen.
const PAGE_MARGIN: f64 = 32.0;
/// The background is drawn at a fraction of the screen's resolution and stretched: it's all soft gradients.
pub const BACKGROUND_STEP: i32 = 2;

const BASE_TOP: [f64; 3] = [210.0, 225.0, 236.0];
const BASE_BOTTOM: [f64; 3] = [222.0, 232.0, 241.0];
const SHADOW: f64 = 0.12;
const SHADOW_SPREAD: f64 = 20.0;

/// The design's display, as a multiple of its page: the blobs are placed on it, so they stay around the page.
const DESIGN_DISPLAY: (f64, f64) = (1920.0 / PAGE_SIZE.0, 1080.0 / PAGE_SIZE.1);

/// A soft color blob: center and radii as shares of the design's display, color, and strength at its center.
struct Blob {
    center: (f64, f64),
    radius: (f64, f64),
    color: [f64; 3],
    strength: f64,
}

const BLOBS: [Blob; 4] = [
    Blob {
        center: (0.62, 0.08),
        radius: (0.14, 0.12),
        color: [184.0, 214.0, 252.0],
        strength: 0.7,
    },
    Blob {
        center: (0.45, 0.85),
        radius: (0.34, 0.22),
        color: [153.0, 184.0, 239.0],
        strength: 0.95,
    },
    Blob {
        center: (0.80, 0.62),
        radius: (0.10, 0.20),
        color: [166.0, 177.0, 216.0],
        strength: 0.8,
    },
    Blob {
        center: (0.20, 0.62),
        radius: (0.08, 0.24),
        color: [169.0, 200.0, 248.0],
        strength: 0.7,
    },
];

/// The page's rectangle on a display: centered at the design's size, smaller on a small display, or the whole display when
/// even the smallest page doesn't fit.
pub fn page_rect(display: RECT, scale: f64) -> RECT {
    let (width, height) = (f64::from(display.right - display.left), f64::from(display.bottom - display.top));
    let margin = 2.0 * PAGE_MARGIN * scale;
    let page_width = (PAGE_SIZE.0 * scale).min(width - margin);
    let page_height = (PAGE_SIZE.1 * scale).min(height - margin);
    if page_width < PAGE_MIN.0 * scale || page_height < PAGE_MIN.1 * scale {
        return display;
    }
    let (page_width, page_height) = (page_width.round() as i32, page_height.round() as i32);
    let left = display.left + (display.right - display.left - page_width) / 2;
    let top = display.top + (display.bottom - display.top - page_height) / 2;
    RECT {
        left,
        top,
        right: left + page_width,
        bottom: top + page_height,
    }
}

/// The background of a screen, `BACKGROUND_STEP` pixels per value, as 0x00RRGGBB values row by row from the top. The
/// blobs sit around the page as in the design, and the page casts a soft shadow. The page itself is white, like WebView2
/// before it loads anything, so the screen looks right before WebView2 starts.
pub fn background(screen_width: i32, screen_height: i32, display: RECT, page: RECT, scale: f64) -> (i32, i32, Vec<u32>) {
    let width = (screen_width / BACKGROUND_STEP).max(1);
    let height = (screen_height / BACKGROUND_STEP).max(1);
    let to_screen = |i: i32| f64::from(i * BACKGROUND_STEP + BACKGROUND_STEP / 2);
    let frame_width = f64::from((page.right - page.left).max(1)) * DESIGN_DISPLAY.0;
    let frame_height = f64::from((page.bottom - page.top).max(1)) * DESIGN_DISPLAY.1;
    let frame_left = f64::from(page.left + page.right) / 2.0 - frame_width / 2.0;
    let frame_top = f64::from(page.top + page.bottom) / 2.0 - frame_height / 2.0;
    let across: Vec<f64> = (0..width).map(|x| (to_screen(x) - frame_left) / frame_width).collect();
    let down: Vec<f64> = (0..height).map(|y| (to_screen(y) - frame_top) / frame_height).collect();
    // Gaussians are separable, so each blob and the shadow cost one factor per column and one per row.
    let falloff = |at: f64, center: f64, radius: f64| (-((at - center) / radius).powi(2)).exp();
    let blob_columns: Vec<Vec<f64>> = BLOBS
        .iter()
        .map(|b| across.iter().map(|&u| falloff(u, b.center.0, b.radius.0)).collect())
        .collect();
    let blob_rows: Vec<Vec<f64>> = BLOBS
        .iter()
        .map(|b| down.iter().map(|&v| falloff(v, b.center.1, b.radius.1)).collect())
        .collect();
    let has_shadow = page != display;
    let spread = SHADOW_SPREAD * scale;
    let shadow_offset = 4.0 * scale;
    let outside = |at: f64, low: f64, high: f64| {
        let d = (low - at).max(at - high).max(0.0);
        (-(d / spread).powi(2)).exp()
    };
    let shadow_columns: Vec<f64> = (0..width)
        .map(|x| outside(to_screen(x), f64::from(page.left), f64::from(page.right)))
        .collect();
    let shadow_rows: Vec<f64> = (0..height)
        .map(|y| {
            outside(
                to_screen(y),
                f64::from(page.top) + shadow_offset,
                f64::from(page.bottom) + shadow_offset,
            )
        })
        .collect();

    let in_page_columns: Vec<bool> = (0..width)
        .map(|x| (f64::from(page.left)..f64::from(page.right)).contains(&to_screen(x)))
        .collect();
    let in_page_rows: Vec<bool> = (0..height)
        .map(|y| (f64::from(page.top)..f64::from(page.bottom)).contains(&to_screen(y)))
        .collect();

    let mut pixels = Vec::with_capacity((width * height) as usize);
    for (y, &v) in down.iter().enumerate() {
        let t = v.clamp(0.0, 1.0);
        let base: [f64; 3] = std::array::from_fn(|c| BASE_TOP[c] + (BASE_BOTTOM[c] - BASE_TOP[c]) * t);
        for (x, &shadow_column) in shadow_columns.iter().enumerate() {
            if in_page_rows[y] && in_page_columns[x] {
                pixels.push(0x00FF_FFFF);
                continue;
            }
            let mut color = base;
            for (b, blob) in BLOBS.iter().enumerate() {
                let weight = blob.strength * blob_columns[b][x] * blob_rows[b][y];
                color = std::array::from_fn(|c| color[c] + (blob.color[c] - color[c]) * weight);
            }
            let shade = if has_shadow {
                1.0 - SHADOW * shadow_column * shadow_rows[y]
            } else {
                1.0
            };
            let [r, g, b] = color.map(|c| (c * shade).round().clamp(0.0, 255.0) as u32);
            pixels.push((r << 16) | (g << 8) | b);
        }
    }
    (width, height, pixels)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn rect(left: i32, top: i32, right: i32, bottom: i32) -> RECT {
        RECT { left, top, right, bottom }
    }

    #[test]
    fn page_rect_sizes() {
        let cases = [
            // The design's page, centered, whatever the resolution; larger with scaling.
            ("1080p", rect(0, 0, 1920, 1080), 1.0, rect(350, 155, 1570, 925)),
            ("1440p", rect(0, 0, 2560, 1440), 1.0, rect(670, 335, 1890, 1105)),
            ("4K", rect(0, 0, 3840, 2160), 1.0, rect(1310, 695, 2530, 1465)),
            ("4K at 150%", rect(0, 0, 3840, 2160), 1.5, rect(1005, 502, 2835, 1657)),
            // Small displays get a smaller page, or the whole display.
            ("1366x768", rect(0, 0, 1366, 768), 1.0, rect(73, 32, 1293, 736)),
            ("720p at 150%", rect(0, 0, 1280, 720), 1.5, rect(0, 0, 1280, 720)),
            ("1280x800 at 125%", rect(0, 0, 1280, 800), 1.25, rect(0, 0, 1280, 800)),
            // A main display that doesn't start at the screen's corner.
            ("offset", rect(1920, 200, 3840, 1280), 1.0, rect(2270, 355, 3490, 1125)),
        ];
        for (name, display, scale, want) in cases {
            assert_eq!(page_rect(display, scale), want, "{name}");
        }
    }

    #[test]
    fn background_covers_the_screen() {
        let display = rect(0, 0, 1920, 1080);
        let page = page_rect(display, 1.0);
        let (width, height, pixels) = background(3840, 1080, display, page, 1.0);
        assert_eq!((width, height), (1920, 540));
        assert_eq!(pixels.len(), (width * height) as usize);
        assert!(pixels.iter().all(|p| p >> 24 == 0));
        // Light everywhere: no blob or shadow turns it dark.
        let min_green = pixels.iter().map(|p| (p >> 8) & 0xff).min().unwrap_or(0);
        assert!(min_green > 150, "{min_green}");
        // The page is white, and the background starts right outside it. Corners are inset a step: values sample the
        // middle of their pixels.
        let at = |x: i32, y: i32| pixels[((y / BACKGROUND_STEP) * width + x / BACKGROUND_STEP) as usize];
        let (center_x, center_y) = ((page.left + page.right) / 2, (page.top + page.bottom) / 2);
        for (x, y) in [
            (center_x, center_y),
            (page.left + BACKGROUND_STEP, page.top + BACKGROUND_STEP),
            (page.right - BACKGROUND_STEP, page.bottom - BACKGROUND_STEP),
        ] {
            assert_eq!(at(x, y), 0x00FF_FFFF, "{x},{y}");
        }
        for (x, y) in [(page.left - 4, center_y), (center_x, page.bottom + 4), (5, 5), (3000, center_y)] {
            assert_ne!(at(x, y), 0x00FF_FFFF, "{x},{y}");
        }
    }
}
