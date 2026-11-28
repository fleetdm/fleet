// Spike module: built from tmp/zt/wv2 (go.mod "wv2spike") with github.com/jchv/go-webview2 replaced by a local copy whose
// CreateCoreWebView2ControllerCompleted checks int32(res) < 0; upstream checks int64(res) and misses every failure HRESULT.
// wv2spike: can WebView2 show Fleet's existing setup page on the Windows sign-in screen, display-only?
// Run as SYSTEM on winsta0\Winlogon: wv2spike.exe <url>. Logs timings to C:\ProgramData\FleetZT\wv2.log.
package main

import (
	"log"
	"os"
	"time"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

var (
	user32       = windows.NewLazySystemDLL("user32.dll")
	setWindowPos = user32.NewProc("SetWindowPos")
	setWindowLng = user32.NewProc("SetWindowLongPtrW")
	enableWindow = user32.NewProc("EnableWindow")
	sysMetrics   = user32.NewProc("GetSystemMetrics")
)

func main() {
	start := time.Now()
	base := os.Getenv("WV2DIR")
	if base == "" {
		base = `C:\ProgramData\FleetZT`
	}
	lf, _ := os.OpenFile(base+`\wv2.log`, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	log.SetOutput(lf)
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	log.Printf("start, url %s", os.Args[1])
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:      base + `\wv2data`,
		WindowOptions: webview2.WindowOptions{Title: "Fleet"},
	})
	if w == nil {
		log.Printf("webview2 create FAILED after %v", time.Since(start))
		os.Exit(1)
	}
	log.Printf("webview2 created after %v", time.Since(start))
	hwnd := uintptr(w.Window())
	sw, _, _ := sysMetrics.Call(0)
	sh, _, _ := sysMetrics.Call(1)
	const gwlStyle = ^uintptr(15) // -16
	setWindowLng.Call(hwnd, gwlStyle, 0x80000000|0x10000000) // WS_POPUP | WS_VISIBLE
	setWindowPos.Call(hwnd, ^uintptr(0), 0, 0, sw, sh, 0x0040|0x0020) // HWND_TOPMOST, SWP_SHOWWINDOW|SWP_FRAMECHANGED
	if len(os.Args) < 3 || os.Args[2] != "input" {
		enableWindow.Call(hwnd, 0) // display-only: the window and the browser get no keyboard or mouse input
		log.Printf("input disabled")
	}
	_ = w.Bind("fleetLoaded", func() { log.Printf("page load event after %v", time.Since(start)) })
	w.Init(`window.addEventListener('load', () => window.fleetLoaded());
new MutationObserver((_, o) => { if (document.querySelector('.setting-up-your-device, [class*="setting-up-your-device"]')) { window.fleetLoaded(); o.disconnect(); } })
  .observe(document, {subtree: true, childList: true});`)
	w.Navigate(os.Args[1])
	w.Run()
}
