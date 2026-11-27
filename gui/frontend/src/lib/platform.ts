// The platform the page is drawn on, as <html data-platform="linux">, for the
// `linux:` Tailwind variant. Only WebKitGTK's user agent says Linux: Windows'
// WebView2 and macOS's WKWebView don't, so nothing they draw changes.
//
// On Linux the GUI renders with WebKitGTK, which is touchy about two things
// that WebView2 and WKWebView draw for free:
//  - backdrop-filter: with the GPU on, WebKitGTK 2.54's DMA-BUF renderer stops
//    painting once a page has ~20 of them, so index.css drops every backdrop
//    blur under this marker.
//  - blurred box-shadows: in software rendering (GOPLEXCLI_GUI_GPU=off) one under each grid
//    card roughly halves the scrolling frame rate on a HiDPI display, so grid
//    cards drop them under `linux:shadow-none`. Rings and borders stay.

/** Mark <html> with the platform; once, at startup. */
export function markPlatform(): void {
  if (/Linux/.test(navigator.userAgent) && !/Android/.test(navigator.userAgent)) {
    document.documentElement.dataset.platform = "linux";
  }
}
