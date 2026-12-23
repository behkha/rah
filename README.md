# Rah

A small desktop app for macOS and Windows 11. It works out which operator the computer is on, tries a person's own
proxy configs with every setting that fits them on that line, connects with the best and remembers it for next time.

- `engine/` everything but the window: links, settings to try (`setup.go`), measuring, the search, the running
  connection (`live.go`), following the network (`app.go`), the window's API (`api.go`).
  Xray-core is built in as a library.
- `engine/helper*.go` the part that carries the whole computer's traffic. It runs with system rights, takes a link, an
  address and a setup, and builds the core's config itself. Raise `helperVersion` when it changes.
- `ui/` the window: plain HTML, CSS and JavaScript, no build step.
- `main.go` window, tray icon, start at login (Wails v3).

Build for this Mac: `build/mac.sh`, result in `dist/Rah.app`. The Windows installer is built and tried out by
`.github/workflows/windows.yml` on every push; `build/test/drive.mjs` is the test, `cmd/farend` its throwaway server.

`go run -tags lab ./cmd/lab <links file>` runs a search in the terminal and prints every trial.
`Rah serve` shows the window's pages in a browser for work on them.

A `configs.txt` beside the app (Mac) or beside the installer (Windows) is taken in at the first start.
Never commit one: links contain private keys.

Uses Xray-core (MPL-2.0), Wails (MIT), Wintun (its own licence, in the installer), qrcode-generator (MIT) and the
IP-to-operator table of iptoasn.com (public domain).
