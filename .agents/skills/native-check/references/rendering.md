# Proving What Is Painted

An element in the DOM can still paint nothing: covered by another layer, or clipped to zero
width by a table cell's padding. Locator counts, `dispatchEvent` clicks, and screenshots taken
after an interaction all pass in that case.

- Capture the resting state first: collapsed, not hovered, first paint. Look at the pixels.
- When a click is part of the proof in a browser, use a real `.click()`. It needs a visible
  target, so an invisible one fails.
- In a table cell, `.grid-cell-content` must be at least as wide as its child.
- The app renders in WebKit on macOS. A pass in Chromium or jsdom does not prove focus or
  scrolling there.

## A Screenshot Of The Window

`screencapture -x -o -l <CGWindowID>` captures one window. Get the ID from
`CGWindowListCopyWindowInfo` (owner `Luxury Yacht`).

## WebKit Probe

For focus, blur, and scroll bugs, reproduce in real WebKit before changing code:

- Load a `WKWebView` in an `NSWindow` from a small compiled Swift script, and run the page's
  steps with `callAsyncJavaScript`. Bundle the real component with the repository's `esbuild`.
- For key presses, make the app `.accessory`, activate it, make the web view first responder,
  and send `NSEvent.keyEvent` through `NSApp.sendEvent`. `document.hasFocus()` must be true, or
  `:focus-visible` never matches. Synthetic `NSEvent` mouse clicks never reach the page: use
  `focus({ focusVisible: false })` for the state after a click.
- Or mount the real components on a scratch Vite page (`createServer` with the repository's
  `vite.config.ts`, a scratch `cacheDir`, and `/wails/runtime` stubbed) and drive it with
  Playwright's WebKit.
- Size it like the app: tall rows, a short viewport, and enough rows for a nested table to run
  past its parent's bottom edge.
- When undoing a change alters a measurement, that is a regression to report, not the old
  normal.

## Static CSS

`qlmanage -t -s 1200 -o <dir> page.html` renders a page through WebKit without a browser. Link
the app's real CSS by absolute path and copy the component's emitted markup. Light is the
`:root` default, so leave `<html>` bare and wrap only the dark part in
`[data-appearance-mode="dark"]`. It proves painting, not wiring. Scale with
`transform: scale()`, because `zoom` changes what a container query measures.

## Moving CSS

`App-*.css` loads first and lazy chunks load after it. Inside `App-*.css` some component CSS
comes before `modals.css`, so rules of equal specificity can change winners when they move. To
prove a move changes nothing, build before and after, load each build's CSS in that order, and
compare element rectangles at several window sizes.
