//go:build ignore

// ztwindow: the POC's full-screen Fleet setup window for the Windows sign-in screen. ztagent starts it as SYSTEM on
// winsta0\Winlogon. Native Win32 plus GDI+ (no .NET), so it draws immediately on a fresh device. The look follows Fleet's
// SettingUpYourDevice page: a white card, a Process/Status table, Fleet's status icons and Inter.
//
// It reads state.json and draws it. Its only input is the Retry button, which writes retry-requested.txt (a product would use
// a pipe to orbit that only SYSTEM can write). It never starts processes or opens anything.
//
// Build: GOOS=windows GOARCH=amd64 go build -ldflags -H=windowsgui -o ztwindow.exe ./ai/zero-touch/logon-plugin-poc/window/main.go
package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const dir = `C:\ProgramData\FleetZT`

type item struct {
	Kind   string `json:"kind"` // software, script
	Name   string `json:"name"`
	Icon   string `json:"icon"`
	State  string `json:"state"` // pending, running, done, failed
	Detail string `json:"detail,omitempty"`
}

type state struct {
	Phase string `json:"phase"` // signin, setup, ready, done
	Items []item `json:"items,omitempty"`
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	gdiplus  = windows.NewLazySystemDLL("gdiplus.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
)

func u(name string) func(...uintptr) uintptr {
	p := user32.NewProc(name)
	return func(a ...uintptr) uintptr { r, _, _ := p.Call(a...); return r }
}

func g(name string) func(...uintptr) uintptr {
	p := gdi32.NewProc(name)
	return func(a ...uintptr) uintptr { r, _, _ := p.Call(a...); return r }
}

func gp(name string) func(...uintptr) uintptr {
	p := gdiplus.NewProc(name)
	return func(a ...uintptr) uintptr { r, _, _ := p.Call(a...); return r }
}

var (
	registerClassEx  = u("RegisterClassExW")
	createWindowEx   = u("CreateWindowExW")
	defWindowProc    = u("DefWindowProcW")
	getMessage       = u("GetMessageW")
	translateMessage = u("TranslateMessage")
	dispatchMessage  = u("DispatchMessageW")
	postQuitMessage  = u("PostQuitMessage")
	destroyWindow    = u("DestroyWindow")
	beginPaint       = u("BeginPaint")
	endPaint         = u("EndPaint")
	invalidateRect   = u("InvalidateRect")
	setTimer         = u("SetTimer")
	getSystemMetrics = u("GetSystemMetrics")
	loadCursor       = u("LoadCursorW")
	setCursor        = u("SetCursor")
	setForeground    = u("SetForegroundWindow")
	setFocus         = u("SetFocus")
	setDPIAware      = u("SetProcessDPIAware")
	createCompatDC   = g("CreateCompatibleDC")
	createCompatBmp  = g("CreateCompatibleBitmap")
	selectObject     = g("SelectObject")
	bitBlt           = g("BitBlt")
	deleteDC         = g("DeleteDC")
	deleteObject     = g("DeleteObject")

	gdipStartup          = gp("GdiplusStartup")
	gdipCreateFromHDC    = gp("GdipCreateFromHDC")
	gdipDeleteGraphics   = gp("GdipDeleteGraphics")
	gdipSetSmoothing     = gp("GdipSetSmoothingMode")
	gdipSetTextHint      = gp("GdipSetTextRenderingHint")
	gdipSetInterpolation = gp("GdipSetInterpolationMode")
	gdipSetPixelOffset   = gp("GdipSetPixelOffsetMode")
	gdipCreateSolidFill  = gp("GdipCreateSolidFill")
	gdipCreateLineBrush  = gp("GdipCreateLineBrushI")
	gdipDeleteBrush      = gp("GdipDeleteBrush")
	gdipFillRect         = gp("GdipFillRectangleI")
	gdipCreatePen        = gp("GdipCreatePen1")
	gdipSetPenCaps       = gp("GdipSetPenLineCap197819")
	gdipDeletePen        = gp("GdipDeletePen")
	gdipDrawLine         = gp("GdipDrawLineI")
	gdipDrawArc          = gp("GdipDrawArcI")
	gdipCreatePath       = gp("GdipCreatePath")
	gdipAddPathArc       = gp("GdipAddPathArcI")
	gdipClosePath        = gp("GdipClosePathFigure")
	gdipFillPath         = gp("GdipFillPath")
	gdipDrawPath         = gp("GdipDrawPath")
	gdipDeletePath       = gp("GdipDeletePath")
	gdipLoadImage        = gp("GdipLoadImageFromFile")
	gdipDrawImageRect    = gp("GdipDrawImageRectI")
	gdipNewFontColl      = gp("GdipNewPrivateFontCollection")
	gdipAddFontFile      = gp("GdipPrivateAddFontFile")
	gdipFamilyCount      = gp("GdipGetFontCollectionFamilyCount")
	gdipFamilyList       = gp("GdipGetFontCollectionFamilyList")
	gdipFamilyName       = gp("GdipGetFamilyName")
	gdipFamilyFromName   = gp("GdipCreateFontFamilyFromName")
	gdipCreateFont       = gp("GdipCreateFont")
	gdipTypographic      = gp("GdipStringFormatGetGenericTypographic")
	gdipCloneFormat      = gp("GdipCloneStringFormat")
	gdipSetFormatFlags   = gp("GdipSetStringFormatFlags")
	gdipSetFormatAlign   = gp("GdipSetStringFormatAlign")
	gdipDrawString       = gp("GdipDrawString")
	gdipMeasureString    = gp("GdipMeasureString")
	gdipCellAscent       = gp("GdipGetCellAscent")
	gdipEmHeight         = gp("GdipGetEmHeight")
)

// font carries what's needed to line up runs of different weights on one baseline and to space lines like Fleet's CSS (1.5).
type font struct {
	h      uintptr
	size   float32
	ascent float32
}

func (f *font) lineHeight() float32 { return f.size * 1.5 }

// Fleet's palette (frontend/styles/var/colors.scss).
const (
	fleetBlack   = 0xff192147
	fleetBlack75 = 0xff515774
	fleetBlack50 = 0xff8b8fa2
	fleetBlack10 = 0xffe2e4ea
	fleetBlack5  = 0xfff4f4f6
	fleetGreen   = 0xff009a7d
	greenOver    = 0xff00886c
	greenDown    = 0xff00775f
	errorText    = 0xffa2152c
	errorBg      = 0xfffdf2f3
	white        = 0xffffffff
	bgTop        = 0xfff1f5fa
)

type rectF struct{ X, Y, W, H float32 }
type rect struct{ L, T, R, B int32 }
type point struct{ X, Y int32 }

var (
	hwnd           uintptr
	cur            state
	stateMod       time.Time
	screenW        int32
	screenH        int32
	spin           float64
	images         = map[string]uintptr{}
	fontRegular    *font
	fontSemibold   *font
	fontTitle      *font
	fontSmall      *font
	fmtTypo        uintptr
	fmtCenter      uintptr
	btnRect        rect
	btnVisible     bool
	btnHover       bool
	btnDown        bool
	retryRequested bool
)

func f32(v float32) uintptr { return uintptr(math.Float32bits(v)) }
func wstr(s string) uintptr { p, _ := windows.UTF16PtrFromString(s); return uintptr(unsafe.Pointer(p)) }

func brush(argb uint32) uintptr {
	var b uintptr
	gdipCreateSolidFill(uintptr(argb), uintptr(unsafe.Pointer(&b)))
	return b
}

func fillRect(gr uintptr, argb uint32, x, y, w, h int32) {
	b := brush(argb)
	gdipFillRect(gr, b, uintptr(x), uintptr(y), uintptr(w), uintptr(h))
	gdipDeleteBrush(b)
}

func roundRect(gr uintptr, x, y, w, h, r int32, fill, border uint32) {
	var p uintptr
	gdipCreatePath(0, uintptr(unsafe.Pointer(&p)))
	d := 2 * r
	gdipAddPathArc(p, uintptr(x), uintptr(y), uintptr(d), uintptr(d), f32(180), f32(90))
	gdipAddPathArc(p, uintptr(x+w-d), uintptr(y), uintptr(d), uintptr(d), f32(270), f32(90))
	gdipAddPathArc(p, uintptr(x+w-d), uintptr(y+h-d), uintptr(d), uintptr(d), f32(0), f32(90))
	gdipAddPathArc(p, uintptr(x), uintptr(y+h-d), uintptr(d), uintptr(d), f32(90), f32(90))
	gdipClosePath(p)
	if fill != 0 {
		b := brush(fill)
		gdipFillPath(gr, b, p)
		gdipDeleteBrush(b)
	}
	if border != 0 {
		var pen uintptr
		gdipCreatePen(uintptr(border), f32(1), 2, uintptr(unsafe.Pointer(&pen)))
		gdipDrawPath(gr, pen, p)
		gdipDeletePen(pen)
	}
	gdipDeletePath(p)
}

func line(gr uintptr, argb uint32, x1, y1, x2, y2 int32) {
	var pen uintptr
	gdipCreatePen(uintptr(argb), f32(1), 2, uintptr(unsafe.Pointer(&pen)))
	gdipDrawLine(gr, pen, uintptr(x1), uintptr(y1), uintptr(x2), uintptr(y2))
	gdipDeletePen(pen)
}

func image(name string) uintptr {
	if img, ok := images[name]; ok {
		return img
	}
	var img uintptr
	if name != "" && !strings.ContainsAny(name, `\/:`) {
		gdipLoadImage(wstr(filepath.Join(dir, "ui", name)), uintptr(unsafe.Pointer(&img)))
	}
	images[name] = img
	return img
}

func drawImage(gr uintptr, name string, x, y, w, h int32) {
	if img := image(name); img != 0 {
		gdipDrawImageRect(gr, img, uintptr(x), uintptr(y), uintptr(w), uintptr(h))
	}
}

func measure(gr uintptr, f *font, s string) float32 {
	layout := rectF{0, 0, 10000, 10000}
	var box rectF
	gdipMeasureString(gr, wstr(s), ^uintptr(0), f.h, uintptr(unsafe.Pointer(&layout)), fmtTypo, uintptr(unsafe.Pointer(&box)), 0, 0)
	return box.W
}

// run draws one line of s with its baseline at y and returns its width.
func run(gr uintptr, f *font, argb uint32, s string, x, baseline float32) float32 {
	b := brush(argb)
	r := rectF{x, baseline - f.ascent, 10000, 10000}
	gdipDrawString(gr, wstr(s), ^uintptr(0), f.h, uintptr(unsafe.Pointer(&r)), fmtTypo, b)
	gdipDeleteBrush(b)
	return measure(gr, f, s)
}

func wrap(gr uintptr, f *font, s string, width float32) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Fields(s) {
		next := strings.TrimSpace(cur + " " + w)
		if cur != "" && measure(gr, f, next) > width {
			lines = append(lines, cur)
			next = w
		}
		cur = next
	}
	return append(lines, cur)
}

// para draws s wrapped to width starting at top y and returns the height used (draw=false only measures).
func para(gr uintptr, f *font, argb uint32, s string, x, y, width float32, draw, center bool) float32 {
	lines := wrap(gr, f, s, width)
	lh := f.lineHeight()
	if draw {
		for i, l := range lines {
			lx := x
			if center {
				lx = x + (width-measure(gr, f, l))/2
			}
			run(gr, f, argb, l, lx, y+float32(i)*lh+lh/2+f.size*0.365)
		}
	}
	return float32(len(lines)) * lh
}

func spinner(gr uintptr, x, y, size int32) {
	var pen uintptr
	gdipCreatePen(uintptr(fleetBlack10), f32(2), 2, uintptr(unsafe.Pointer(&pen)))
	gdipDrawArc(gr, pen, uintptr(x+1), uintptr(y+1), uintptr(size-2), uintptr(size-2), f32(0), f32(360))
	gdipDeletePen(pen)
	gdipCreatePen(uintptr(fleetGreen), f32(2), 2, uintptr(unsafe.Pointer(&pen)))
	gdipSetPenCaps(pen, 2, 2, 2) // round caps
	gdipDrawArc(gr, pen, uintptr(x+1), uintptr(y+1), uintptr(size-2), uintptr(size-2), f32(float32(spin)), f32(100))
	gdipDeletePen(pen)
}

var labels = map[string]map[string]string{
	"software": {"pending": "Pending", "running": "Installing", "done": "Installed", "failed": "Failed"},
	"script":   {"pending": "Pending", "running": "Running", "done": "Ran", "failed": "Failed"},
}

func verb(kind string) string {
	if kind == "script" {
		return "Run "
	}
	return "Install "
}

func paint(gr uintptr) {
	// Background: the same soft gradient as the POC's kiosk password page.
	var b uintptr
	p1, p2 := point{0, 0}, point{0, 320}
	gdipCreateLineBrush(uintptr(unsafe.Pointer(&p1)), uintptr(unsafe.Pointer(&p2)), uintptr(bgTop), uintptr(white), 0, uintptr(unsafe.Pointer(&b)))
	gdipFillRect(gr, b, 0, 0, uintptr(screenW), 320)
	gdipDeleteBrush(b)
	fillRect(gr, white, 0, 320, screenW, screenH-320)

	const cardW = 640
	const pad = 32
	inner := float32(cardW - 2*pad)
	x := (screenW - cardW) / 2

	// Measure the card's content height first so the card can be centered vertically.
	// mid returns the baseline that vertically centers a line of f on centerY (Inter's cap height is about 0.73 em).
	mid := func(f *font, centerY float32) float32 { return centerY + f.size*0.365 }
	content := func(draw bool, top int32) int32 {
		y := float32(top + pad)
		cx := float32(x + pad)
		switch cur.Phase {
		case "signin":
			y += para(gr, fontTitle, fleetBlack, "Sign in to set up your device", cx, y, inner, draw, false) + 4
			msg := "Scan the code with your phone's camera and sign in with your work account. Fleet will then set up this computer for you."
			y += para(gr, fontRegular, fleetBlack75, msg, cx, y, inner, draw, false) + 24
			if draw {
				roundRect(gr, int32(cx)+int32(inner)/2-112, int32(y), 224, 224, 8, white, fleetBlack10)
				drawImage(gr, "qr.png", int32(cx)+int32(inner)/2-100, int32(y)+12, 200, 200)
			}
			y += 224 + 12
			y += para(gr, fontSmall, fleetBlack50, "Open your phone's camera and point it at the code.", cx, y, inner, draw, true)
		default:
			title := "Setting up your device..."
			if cur.Phase == "ready" {
				title = "Configuration complete"
			}
			y += para(gr, fontTitle, fleetBlack, title, cx, y, inner, draw, false) + 4
			msg := "Your computer is currently being configured by your organization. Please don't attempt to restart or shut down the computer unless prompted to do so."
			y += para(gr, fontRegular, fleetBlack75, msg, cx, y, inner, draw, false) + 24
			// Table: Process | Status, as in SetupStatusTable.
			statusX := cx + inner - 136
			const headH, rowH = 44, 56
			if draw {
				roundRect(gr, int32(cx), int32(y), int32(inner), int32(headH+rowH*len(cur.Items)), 6, white, fleetBlack10)
				fillRect(gr, fleetBlack5, int32(cx)+1, int32(y)+1, int32(inner)-1, headH-1)
				run(gr, fontSemibold, fleetBlack, "Process", cx+16, mid(fontSemibold, y+headH/2))
				run(gr, fontSemibold, fleetBlack, "Status", statusX, mid(fontSemibold, y+headH/2))
			}
			y += headH
			var failed *item
			for i := range cur.Items {
				it := &cur.Items[i]
				if draw {
					c := y + rowH/2
					line(gr, fleetBlack10, int32(cx)+1, int32(y), int32(cx+inner)-1, int32(y))
					if it.Kind == "script" {
						drawImage(gr, it.Icon, int32(cx)+18, int32(c)-12, 20, 24)
					} else {
						drawImage(gr, it.Icon, int32(cx)+16, int32(c)-12, 24, 24)
					}
					base := mid(fontRegular, c)
					w := run(gr, fontRegular, fleetBlack, verb(it.Kind), cx+52, base)
					run(gr, fontSemibold, fleetBlack, it.Name, cx+52+w, base)
					ix, iy := int32(statusX), int32(c)-8
					switch it.State {
					case "done":
						drawImage(gr, "success.png", ix, iy, 16, 16)
					case "failed":
						drawImage(gr, "error.png", ix, iy, 16, 16)
					case "running":
						spinner(gr, ix, iy, 16)
					default:
						drawImage(gr, "pending.png", ix, iy, 16, 16)
					}
					lbl := labels[it.Kind][it.State]
					if lbl == "" {
						lbl = labels[it.Kind]["pending"]
					}
					run(gr, fontRegular, fleetBlack75, lbl, statusX+24, base)
				}
				if it.State == "failed" && failed == nil {
					failed = it
				}
				y += rowH
			}
			btnVisible = false
			if failed != nil {
				y += 16
				msg := failed.Name + " failed. " + failed.Detail
				textW := inner - 44 - 16 - 100 - 24
				h := para(gr, fontRegular, errorText, msg, 0, 0, textW, false, false)
				boxH := h + 32
				if boxH < 72 {
					boxH = 72
				}
				if draw {
					roundRect(gr, int32(cx), int32(y), int32(inner), int32(boxH), 6, errorBg, 0)
					drawImage(gr, "error.png", int32(cx)+16, int32(y+boxH/2)-8, 16, 16)
					para(gr, fontRegular, errorText, msg, cx+44, y+(boxH-h)/2, textW, true, false)
					btnRect = rect{int32(cx+inner) - 16 - 100, int32(y+boxH/2) - 20, int32(cx+inner) - 16, int32(y+boxH/2) + 20}
					btnVisible = true
					fill := uint32(fleetGreen)
					label := "Retry"
					switch {
					case retryRequested:
						fill, label = fleetBlack50, "Retrying..."
					case btnDown:
						fill = greenDown
					case btnHover:
						fill = greenOver
					}
					roundRect(gr, btnRect.L, btnRect.T, 100, 40, 6, fill, 0)
					lw := measure(gr, fontSemibold, label)
					run(gr, fontSemibold, white, label, float32(btnRect.L)+(100-lw)/2, mid(fontSemibold, float32(btnRect.T)+20))
				}
				y += boxH
			}
		}
		return int32(y) + pad - top
	}
	h := content(false, 0)
	logoH := int32(32)
	top := (screenH-h-logoH-32)/2 + logoH + 32
	drawImage(gr, "fleet-logo.png", (screenW-80)/2, top-logoH-32, 80, logoH)
	roundRect(gr, x, top, cardW, h, 8, white, fleetBlack10)
	content(true, top)
}

func loadState() bool {
	fi, err := os.Stat(filepath.Join(dir, "state.json"))
	if err != nil || fi.ModTime().Equal(stateMod) {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return false
	}
	var s state
	if json.Unmarshal(b, &s) != nil {
		return false
	}
	stateMod, cur = fi.ModTime(), s
	anyFailed := false
	for _, it := range cur.Items {
		anyFailed = anyFailed || it.State == "failed"
	}
	if !anyFailed {
		retryRequested = false
	}
	return true
}

func running() bool {
	for _, it := range cur.Items {
		if it.State == "running" {
			return true
		}
	}
	return false
}

func retry() {
	if !btnVisible || retryRequested {
		return
	}
	retryRequested = true
	_ = os.WriteFile(filepath.Join(dir, "retry-requested.txt"), []byte(time.Now().UTC().Format(time.RFC3339)), 0o644)
	invalidateRect(hwnd, 0, 0)
}

func inBtn(lp uintptr) bool {
	x, y := int32(int16(lp&0xffff)), int32(int16((lp>>16)&0xffff))
	return btnVisible && x >= btnRect.L && x < btnRect.R && y >= btnRect.T && y < btnRect.B
}

const (
	wmDestroy     = 0x0002
	wmPaint       = 0x000F
	wmEraseBkgnd  = 0x0014
	wmSetCursor   = 0x0020
	wmKeyDown     = 0x0100
	wmTimer       = 0x0113
	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
)

func wndProc(h, msg, wp, lp uintptr) uintptr {
	switch msg {
	case wmPaint:
		var ps [72]byte
		hdc := beginPaint(h, uintptr(unsafe.Pointer(&ps[0])))
		mem := createCompatDC(hdc)
		bmp := createCompatBmp(hdc, uintptr(screenW), uintptr(screenH))
		old := selectObject(mem, bmp)
		var gr uintptr
		gdipCreateFromHDC(mem, uintptr(unsafe.Pointer(&gr)))
		gdipSetSmoothing(gr, 4)     // antialias
		gdipSetTextHint(gr, 4)      // antialias
		gdipSetInterpolation(gr, 7) // high-quality bicubic
		gdipSetPixelOffset(gr, 4)   // half pixel
		paint(gr)
		gdipDeleteGraphics(gr)
		bitBlt(hdc, 0, 0, uintptr(screenW), uintptr(screenH), mem, 0, 0, 0x00CC0020)
		selectObject(mem, old)
		deleteObject(bmp)
		deleteDC(mem)
		endPaint(h, uintptr(unsafe.Pointer(&ps[0])))
		return 0
	case wmEraseBkgnd:
		return 1
	case wmTimer:
		changed := loadState()
		if cur.Phase == "ready" || cur.Phase == "done" {
			destroyWindow(h)
			return 0
		}
		if running() {
			spin = math.Mod(spin+18, 360)
			changed = true
		}
		if changed {
			invalidateRect(h, 0, 0)
		}
		return 0
	case wmMouseMove:
		if hv := inBtn(lp); hv != btnHover {
			btnHover = hv
			invalidateRect(h, 0, 0)
		}
		return 0
	case wmSetCursor:
		if btnHover && !retryRequested {
			setCursor(loadCursor(0, 32649)) // IDC_HAND
			return 1
		}
	case wmLButtonDown:
		btnDown = inBtn(lp)
		invalidateRect(h, 0, 0)
		return 0
	case wmLButtonUp:
		if btnDown && inBtn(lp) {
			retry()
		}
		btnDown = false
		invalidateRect(h, 0, 0)
		return 0
	case wmKeyDown:
		if wp == 0x0D || wp == 0x20 { // Enter, Space
			retry()
		}
		return 0
	case wmDestroy:
		postQuitMessage(0)
		return 0
	}
	return defWindowProc(h, msg, wp, lp)
}

func loadFonts() {
	var coll uintptr
	gdipNewFontColl(uintptr(unsafe.Pointer(&coll)))
	for _, f := range []string{"Inter-Regular.ttf", "Inter-Semibold.ttf"} {
		gdipAddFontFile(coll, wstr(filepath.Join(dir, "ui", f)))
	}
	// Pick the regular and semibold families by name; fall back to Segoe UI.
	var n int32
	gdipFamilyCount(coll, uintptr(unsafe.Pointer(&n)))
	fams := make([]uintptr, n)
	var found int32
	if n > 0 {
		gdipFamilyList(coll, uintptr(n), uintptr(unsafe.Pointer(&fams[0])), uintptr(unsafe.Pointer(&found)))
	}
	var regular, semibold uintptr
	for _, fam := range fams[:found] {
		var name [32]uint16
		gdipFamilyName(fam, uintptr(unsafe.Pointer(&name[0])), 0)
		s := strings.ToLower(windows.UTF16ToString(name[:]))
		switch {
		case strings.Contains(s, "semi"):
			semibold = fam
		case strings.HasPrefix(s, "inter"):
			regular = fam
		}
	}
	fallback := func(name string) uintptr {
		var fam uintptr
		gdipFamilyFromName(wstr(name), 0, uintptr(unsafe.Pointer(&fam)))
		return fam
	}
	if regular == 0 {
		regular = fallback("Segoe UI")
	}
	if semibold == 0 {
		semibold = fallback("Segoe UI Semibold")
	}
	mk := func(fam uintptr, px float32) *font {
		f := &font{size: px}
		gdipCreateFont(fam, f32(px), 0, 2, uintptr(unsafe.Pointer(&f.h))) // regular style, pixel units
		var asc, em uint16
		gdipCellAscent(fam, 0, uintptr(unsafe.Pointer(&asc)))
		gdipEmHeight(fam, 0, uintptr(unsafe.Pointer(&em)))
		f.ascent = px * 0.97
		if em != 0 {
			f.ascent = px * float32(asc) / float32(em)
		}
		return f
	}
	fontRegular, fontSemibold, fontTitle, fontSmall = mk(regular, 15), mk(semibold, 15), mk(semibold, 22), mk(regular, 13)

	var typo uintptr
	gdipTypographic(uintptr(unsafe.Pointer(&typo)))
	gdipCloneFormat(typo, uintptr(unsafe.Pointer(&fmtTypo)))
	gdipSetFormatFlags(fmtTypo, 0x0800) // MeasureTrailingSpaces, so "Install " keeps its space
	gdipCloneFormat(fmtTypo, uintptr(unsafe.Pointer(&fmtCenter)))
	gdipSetFormatAlign(fmtCenter, 1)
}

func main() {
	runtime.LockOSThread()
	setDPIAware()
	type startupInput struct {
		version  uint32
		callback uintptr
		noThread int32
		noCodecs int32
	}
	var token uintptr
	in := startupInput{version: 1}
	gdipStartup(uintptr(unsafe.Pointer(&token)), uintptr(unsafe.Pointer(&in)), 0)
	loadFonts()
	loadState()

	screenW, screenH = int32(getSystemMetrics(0)), int32(getSystemMetrics(1))
	inst := kernel32.NewProc("GetModuleHandleW")
	hInst, _, _ := inst.Call(0)
	cls := wstr("FleetSetupWindow")
	type wndClassEx struct {
		size                  uint32
		style                 uint32
		wndProc               uintptr
		clsExtra, wndExtra    int32
		instance, icon        uintptr
		cursor, background    uintptr
		menuName, className   uintptr
		iconSm                uintptr
	}
	wc := wndClassEx{wndProc: syscall.NewCallback(wndProc), instance: hInst, cursor: loadCursor(0, 32512), className: cls}
	wc.size = uint32(unsafe.Sizeof(wc))
	registerClassEx(uintptr(unsafe.Pointer(&wc)))
	const wsPopup, wsVisible = 0x80000000, 0x10000000
	const wsExTopmost, wsExToolWindow = 0x00000008, 0x00000080
	hwnd = createWindowEx(wsExTopmost|wsExToolWindow, cls, wstr("Fleet"), wsPopup|wsVisible, 0, 0,
		uintptr(screenW), uintptr(screenH), 0, 0, hInst, 0)
	setForeground(hwnd)
	setFocus(hwnd)
	setTimer(hwnd, 1, 50, 0)

	var m [48]byte
	for getMessage(uintptr(unsafe.Pointer(&m[0])), 0, 0, 0) != 0 {
		translateMessage(uintptr(unsafe.Pointer(&m[0])))
		dispatchMessage(uintptr(unsafe.Pointer(&m[0])))
	}
}
