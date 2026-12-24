---
name: verify
description: Build Rah and check a change by running it - engine, search, window, macOS helper, Windows. Use after any change to app/ and before a commit or an install.
---

# Verify a change to Rah

Pick the checks the change can break, cheapest first. A pass holds only for the state it ran on.

| Changed | Run |
|---|---|
| anything | 1 |
| `measure.go`, `search.go`, `setup.go`, `outbound.go`, `link.go`, `scan.go` | 2 |
| `app.go`, `keep.go`, `find.go`, `api.go`, `store.go` | 3 |
| `ui/` | 4 |
| `live.go`, `names*`, `helper*`, `sysproxy*`, `line*`, `main.go`, `build/` | 5 on the Mac, 6 on Windows |

Before you start
- The installed `/Applications/Rah.app` carries the owner's internet and usually this conversation as well. Never kill it.
  Checks 1 to 4 run beside it: they bind to the real network card.
- `configs.txt` holds private keys. Never print it, commit it or put it in a report. The repository is public: so is
  everything pushed, and every log and file of the Windows run.
- Measure one thing at a time. Two searches on one line spoil each other, and after many in a row the test hosts refuse
  the server (HTTP 429), which looks like a bad config. Ask them from the server before you blame the line.

## 1. Build
```bash
gofmt -l . ; go vet . ./engine && GOOS=windows go vet . ./engine && GOMAXPROCS=5 ./build/mac.sh
```

## 2. The search, in the terminal
```bash
GOMAXPROCS=5 go build -tags lab -ldflags='-s -w' -o /tmp/rah-lab ./cmd/lab
LAB=pass /tmp/rah-lab configs.txt     # which configs get through, three times: the same ones each time
/tmp/rah-lab configs.txt              # a full search with every trial
LABDNS=google LAB=names /tmp/rah-lab configs.txt    # names as programs get them: no 10.10.34.x for YouTube
```

## 3. What people do, without touching the computer's settings
```bash
python3 build/test/flows.py
```
About eight minutes. Every line must say PASS. Data races are counted; the known ones are all inside xray-core.
- Beside the installed app the very first connection takes 31 s: both want port 21080 (issue 7). It is not a slow search.
- On a weak line failures say nothing about the app. A far end on this computer takes the operator out of it:
```bash
go build -tags lab -o /tmp/farend ./cmd/farend && mkdir -p /tmp/far && /tmp/farend /tmp/far &
python3 build/test/flows.py /tmp/far/configs.txt
```

## 4. The window
```bash
go build -o /tmp/rah-dev . && mkdir -p /tmp/rah-data && RAH_DATA=/tmp/rah-data /tmp/rah-dev serve
```
- Look at `127.0.0.1:8872` in the browser pane at 400 x 620 and compare with `design/options.html` (approved: Colour field,
  Quiet), one state after another.
- Then `build/test/pages.swift` (how: at its top). It measures every page in the Mac's own web engine, which lays some
  things out differently: 26 px of a page were once off the window there and nowhere else.
- For full pages copy the owner's `state.json` into that folder and delete it afterwards: it holds the links.

### The code for a phone
After a change to `ForOtherApps`, `fragment` or `xmux`: V2Box on the Mac reads a link the way it does on the iPhone.
```bash
python3 build/test/hello.py 41001 &
open -g -b hossin.asaadi.V2Box 'vless://…@127.0.0.1:41001?…'
```
- Only a made-up link that leads to this computer, never one of the owner's. V2Box tests a new config by itself: do not
  connect, and delete it afterwards.
- 12 to 14 pieces of 100 to 200 bytes: V2Box took the fragment from `fm`. One piece: it dropped it, which it does without a
  word when a value in `fm` is a number instead of text.

## 5. The Mac
The owner's internet drops for a few seconds, so say so first.
```bash
/Applications/Rah.app/Contents/MacOS/Rah --quit; sleep 3; ditto dist/Rah.app /Applications/Rah.app && open /Applications/Rah.app
```
A raised `helperVersion` makes the app ask for the Mac's password once: the owner types it.
- The `mac` job of the workflow installs the helper from a copy marked as downloaded. It does not connect.
- On: a page opens in Chrome or the browser pane. curl is no proof: some lines let its greeting through and drop Chrome's.
- `curl https://www.cloudflare.com/cdn-cgi/trace` shows the server's country, and
  `dscacheutil -q host -a name www.youtube.com` a real address.
- Off: `netstat -rn -f inet | grep 172.19.0` and `scutil --dns | grep 172.19.0` are both empty.
- Browsers only: `scutil --proxy` shows 127.0.0.1, `nscurl` leaves through the server, plain `curl` does not. Gone after Off.

## 6. Windows
Push. `.github/workflows/windows.yml` builds the installer on a real Windows machine, installs it, and
`build/test/drive.mjs` works its window: helper, connect, names, UDP, search, DNS, crash, resume, browsers only, uninstall.
```bash
gh run watch -R behkha/rah --exit-status $(gh run list -R behkha/rah -L1 --json databaseId -q '.[0].databaseId')
gh run download -R behkha/rah -n report -D /tmp/rah-report
```
Read `report.txt` and look at two or three of the pictures. The same run leaves the installer as `Rah-Windows`.

## 7. Release
1. New version number in `engine/helper.go` (`Version`), `build/rah.nsi` and `winres/winres.json`; the last one needs
   `go run github.com/tc-hib/go-winres@latest make --arch amd64`. Commit, push, wait for the run to pass, both jobs.
2. Build the Mac image from that same commit: `git status --short` is empty, then `GOMAXPROCS=6 ./build/mac.sh release`.
3. Take the installer of that run and publish exactly these two files. `dist/Rah for Windows/` holds private links.
```bash
gh run download -R behkha/rah -n Rah-Windows -D /tmp/rah-windows
gh release create vX.Y.Z -R behkha/rah --target $(git rev-parse HEAD) dist/Rah.dmg /tmp/rah-windows/Rah-Setup.exe
```
4. Download both from the links in the README, without signing in, and compare their checksums.

Not covered anywhere: a real change of operator, sleep and wake, IPv6-only networks, Windows 11 itself (the test machine is
Windows Server). Say "not verified" for those unless the owner tried them.
