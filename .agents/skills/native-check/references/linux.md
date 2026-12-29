# Running The App On Linux From A Mac

An `ubuntu:24.04` container with Xvfb, openbox, and picom runs a production build with the
`mcp` tag. Put it on the `kind` Docker network to reach a temporary Kind cluster. It does not
cover Wayland, GNOME, KDE, or an architecture the host does not run.

- Set the desktop to a loud color and record with ffmpeg, then look at the frames. An unpainted
  window shows a shifted copy of the screen, so counting desktop-colored pixels misses it.
- Look up a window's ID in a retry loop before closing it through the window manager. It is
  often not listed yet.
- Give parallel copies their own `HOME`, D-Bus session, and MCP port, and rewrite the kubeconfig
  path in copied settings.
- Export `GOARCH` for `linux:generate:deb`, or the package is labelled amd64. The `cmd/project`
  tests need `jq`.
