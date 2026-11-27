// The platform the page is drawn on, as <html data-platform="linux">, for the
// `linux:` Tailwind variant. Only WebKitGTK's user agent says Linux: Windows'
// WebView2 and macOS's WKWebView don't, so nothing they draw changes.
//
// On Linux the GUI renders in software (Wails turns WebKitGTK's hardware
// acceleration off without Linux options), and there a blurred box-shadow is
// the costliest thing to repaint while scrolling: one under every card of a
// grid roughly halves the frame rate on a HiDPI display. Grid cards drop
// those shadows under `linux:shadow-none`; rings and borders stay.

/** Mark <html> with the platform; once, at startup. */
export function markPlatform(): void {
  if (/Linux/.test(navigator.userAgent) && !/Android/.test(navigator.userAgent)) {
    document.documentElement.dataset.platform = "linux";
  }
}
