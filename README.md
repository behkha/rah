# Rah

A small desktop app for macOS and Windows 11. It works out which operator the computer is on, tries a person's own
proxy configs with every setting that fits them on that line, connects with the best and remembers it for next time.

- `engine/` everything but the window. Xray-core is built in as a library.
  - `link.go`, `setup.go`, `outbound.go`: what a link says, which settings to try on it, what the core gets.
  - `measure.go`, `search.go`, `find.go`: one trial, a whole search, searches beside a running connection.
  - `app.go`, `keep.go`, `live.go`: following the network, holding the connection to what the person wants, the tunnel.
  - `names*.go`, `sysproxy_*.go`, `store.go`, `api.go`: DNS, browsers only, saved results, what the window asks for.
- `engine/helper*.go` the part that carries the whole computer's traffic. It runs with system rights, takes a link, an
  address and a setup, and builds the core's config itself. Raise `helperVersion` when it changes.
- `ui/` the window: plain HTML, CSS and JavaScript, no build step.
- `main.go` window, tray icon, start at login (Wails v3).

Build for this Mac: `build/mac.sh`, result in `dist/Rah.app`. The Windows installer is built and tried out by
`.github/workflows/windows.yml` on every push; `build/test/drive.mjs` is the test, `cmd/farend` its throwaway server.

How to check a change: `.claude/skills/verify/SKILL.md`.

A `configs.txt` beside the app (Mac) or beside the installer (Windows) is taken in at the first start.
Never commit one: links contain private keys.

Uses Xray-core (MPL-2.0), Wails (MIT), Wintun (its own licence, in the installer), qrcode-generator (MIT) and the
IP-to-operator table of iptoasn.com (public domain).
