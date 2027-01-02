---
name: verify
description: Build Rah and check a change by running it - engine, search, window, macOS helper, Windows - and look into a dropped connection. Use after any change to app/, before a commit or an install, and when "the connection dropped" or "a site does not open".
---

# Verify a change to Rah

"It dropped": go to "Looking into a drop" at the end, soon, because macOS keeps its records for about half a day only.

Pick the checks the change can break, cheapest first. A pass holds only for the state it ran on.

| Changed | Run |
|---|---|
| anything | 1 |
| `measure.go`, `search.go`, `setup.go`, `outbound.go`, `header.go`, `link.go`, `scan.go` | 2 |
| `app.go`, `keep.go`, `door*.go`, `find.go`, `ping.go`, `config.go`, `api.go`, `store.go`, `log.go`, `rules.go`, `extra.go` | 3 |
| `echo*.go` | "Inside pings" in 2, then 5 on the Mac and 6 on Windows |
| `outside.go`, `operator.go` | "Who hears the names" in 2, then 3 |
| `sites.go` | "What sites see" in 4 |
| `ui/` | 4 |
| `update*.go`, `build/rah.nsi` | "An update" in 4, then 6 |
| `live.go`, `door*.go`, `udp.go`, `names*`, `helper*`, `sysproxy*`, `line*`, `update_*`, `rules.go`, `extra.go`, `owner*`, `main.go`, `build/` | 5 on the Mac, 6 on Windows |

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
/tmp/rah-lab configs.txt              # a full search and what each route in it was worth: about 12 s with nine configs
GODEBUG=x509usefallbackroots=1 LAB=worlds TIMES=3 /tmp/rah-lab    # searches on fifteen made-up lines, two minutes, no line needed
LABDNS=google LAB=names /tmp/rah-lab configs.txt    # names as programs get them: no 10.10.34.x for YouTube
LAB=open /tmp/rah-lab configs.txt     # the usual search, then a deep scan (open.go) and the search over what it found
```
Who hears the names, and where the first config that works comes out:
```bash
LABDNS=217.218.155.155 LAB=leak /tmp/rah-lab configs.txt
```
"past the tunnel" has to be `leak` on a line in Iran: there it asks the Iranian server in LABDNS as a program would whose names leak. "as
browsers do" has to be `none`, "nobody answers" `unknown`, "own server" `chosen`. "as programs do now" is what this computer really does.

### A deep scan
`SHUT="<addresses>"` before `LAB=open` counts addresses as shut: with those of `knownEdges` and of the links it is the line as Rah sees it in a
shutdown. Measured on 2027-01-02 on a cut-off line: 16 open of 170 tried in 2.3 s. The made-up line "shut" has far fewer and is searched this
way: a first page within 15 s, never nothing. For the window build a copy whose `knownEdges` are shut addresses: it has to say "Only sites inside
Iran answer" and "Deep scan", and one click connects (mode Proxy, so that nothing on the computer changes). `build/edges.py` renews the list.

### Inside pings
A config with `xicmp` needs a server with the rights to answer pings itself, so no far end on this computer can stand in for it. With a file
that holds only such a link:
```bash
LAB=pass /tmp/rah-lab icmp.txt     # first page in 0.4 to 0.8 s, the next in 0.2 s, three times
```
- Then a full search beside the other configs: it has to come out first where uploads through Cloudflare stand still.
- Downloads far below the line's speed mean that the system's buffer is too small again (`SO_RCVBUF` in `echo_darwin.go`): 25 instead of
  118 Mbit/s on 2027-01-01. macOS grants 8 KB unless asked.
- A tunnel that goes silent under load while small pings still pass: look for "no buffer space available" in the log of the server. Its kernel
  refuses a ping once about 185 wait to go out, and the core's server then drops the whole connection. It needs `net.core.wmem_default` of 1 MB or
  more, or the queue `fq`.
- Windows gives programs the answers to pings but never the pings themselves, so a far end for it has to be a Linux: `design/1.7-checks/` has the
  trial that ran one beside it on GitHub (WSL).
- The pings have to stay on the real network card while Rah is on. Bound to another one, `utun5` for example, they get no answer.
- A phone reads the link as it is: `open -g -b hossin.asaadi.V2Box` with a made-up one that leads to 127.0.0.1, and a program that listens
  to ping answers on this Mac sees 1258 bytes in each.

A change to `search.go` or `measure.go` always needs the made-up lines: throttled addresses, choked uploads, a poor line or a list of
120 servers are never all there on the real one. For each it says how much worse the pick is than the best there is. Up to 15 % is
right, 25 % on "list", 30 % on "poor". Luck decides one search in four on "fading" and one in thirty on "address". So one bad search
proves nothing, but one that finds nothing is always a fault: run `ONLY=poor TIMES=24` as well. Compare before and after at the same
moment, because the load on the computer changes the results. `SHOW=1` prints what each route was worth.

On the real line two searches do not find the same speed: it changed by a factor of five within the hour. Whether a new search picks
worse than the old one only shows when both run in turns and a third measurement compares their winners, one after the other.

## 3. What people do, without touching the computer's settings
```bash
python3 build/test/flows.py
```
About three minutes. Every line must say PASS. After a change to `extra.go`, `live.go`, `rules.go` or `keep.go` also this one, two minutes, with two
far ends of its own whose logs show which tunnel an app, a site and an address took, and what happens when one dies:
```bash
python3 build/test/tunnels.py
```
After a change to `door.go` or to the modes this one, one minute, with a far end of its own: every type, password, port and mode of the proxy.
```bash
python3 build/test/doors.py
```
Data races are counted in all; the known ones are all inside xray-core.
- On a weak line failures say nothing about the app. A far end on this computer takes the operator out of it:
```bash
go build -tags lab -o /tmp/farend ./cmd/farend && mkdir -p /tmp/far && /tmp/farend /tmp/far &
python3 build/test/flows.py /tmp/far/configs.txt
```
- That one goes out the way this computer does. With no VPN on, in Iran, it gets no page, and the first connection fails: use the real configs then.
- On a line that is cut off from the world these fail by nature: network recognised, GitHub, connect without configs.
- After a change to `lookup.go` (a config inside name lookups): `LAB=proxy PORT=33800 lab link.txt` offers every config of a list as a SOCKS proxy and
  prints each second what every name server gave. Load it both ways for 20 s, then open pages for a minute: a connection that stalls shows
  only after thousands of questions. A search with a list whose other configs are dead shows that it comes up as the last resort.
  Stop that program for three seconds under load (`kill -STOP`, `-CONT`): it has to go on at full speed. The made-up lines "dns alone" and
  "dns beside others" hold the rule that nothing else may get through: in the second one DNS must not be among the picks.
- A half that ends with a traceback leaves its server on port 8873 or 8874, and the next run talks to that one. End it first.

## 4. The window
```bash
go build -o /tmp/rah-dev . && mkdir -p /tmp/rah-data && RAH_DATA=/tmp/rah-data /tmp/rah-dev serve
```
- Look at `127.0.0.1:8872` in the browser pane at 400 x 620 and compare with `design/options.html` (approved: Colour field,
  Quiet), one state after another.
- Then `build/test/pages.swift` (how: at its top; `RAH_PORT` when 8872 is taken). It measures every page in the Mac's own web engine, which lays some
  things out differently: 26 px of a page were once off the window there and nowhere else.
- For full pages copy the owner's `state.json` into that folder and delete it afterwards: it holds the links.
- The two ends on the first page take the room that is left, see `fit` in `app.js`. After a change there look at a long operator's name, with
  none to four extra tunnels, a search under way and a note, in both looks: nothing may stick out at the bottom or be cut.
- Look at the list and at "Find the best" with one source of configs and with several, with a dozen and with more than fifty:
  which tabs and groups there are, and which of them are open, depends on it. With ten subscriptions, too, one of them with a
  long name and one that has not loaded: the open tab is always in view, and the arrow shows all.

### What sites see
Click an address on the first page, then Check, in each of these states, on a line in Iran:
- Connected: the Iranian sites see the own address, all others the server's. What a row "Sees" is what `https://<site>/cdn-cgi/trace` shows in
  a browser that is covered. A name that does not exist leads nowhere.
- With a rule for one of them: past the tunnel it sees the own address, blocked nothing. Every change marks the results as old, nothing else
  does.
- Not connected: all see the own address, or the one of another VPN that is on. A site whose name leads to the filter gets nothing.
- In the mode Proxy, with SOCKS5: `tsetmc.com`, an Iranian site whose name does not show it, sees the own address, and the open row says that
  a program with `socks5h://` goes through the tunnel. With HTTP it goes through the tunnel. `curl -x` both ways and
  `lsof -nP -a -p <pid> -iTCP` show whether the page is right: past the tunnel Rah itself connects to the site.
- With a name server that carries blocked sites itself, as some in Iran do, past the tunnel or not connected: `google.com` and
  `github.com` are led to its owner, and sites that say what they see name an address that is neither the own one nor the server's. Such an
  address shows valid certificates of both Google and GitHub, which nobody else's does.

### An update
```bash
node build/test/update.mjs
```
A minute and a half, beside the installed app and in a folder of its own: a copy of Rah asks a pretend GitHub (`build/test/github.mjs`) and loads
what it offers over a line that breaks off. A good version gets the place. One that does not run here gets nothing, not even the way by hand.
One that falls over, at once or after some seconds, gives the place back, and the old one says so. Where the folder cannot be written to, the
disk image opens, and the next click works all the same. GitHub's Mac runs it with the real disk image in /Applications (`real`), also with a
person who quits right after the update. Its Windows runs the installer (6), also one whose program does not start and one whose program falls
over (`build/test/falls.go`). Which GitHub a copy asks is decided when it is built (`-X`, `flags` in
`github.mjs`); the released one cannot be told to ask elsewhere.

Two things every later version has to do, because older copies and installers wait for them:
- answer `Rah version` with its number and nothing else;
- at its start say that it runs, with its process number in `.rah-before-*/runs` beside the app on a Mac and in `%APPDATA%\Rah\updating` on
  Windows, and take the folder or the file away after 20 seconds or when it is quit (`leftBehind`, `proven`).

Never run a development build with `--quit` on a computer where Rah is on: it is passed on to the installed one.

### The logo
`go run ./cmd/icons` writes every icon file, on any system. Then `go run github.com/tc-hib/go-winres@latest make --arch amd64`,
or the Windows program keeps the old one. Look at 16 pixels, on light and on dark.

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
- The `mac` job of the workflow installs the helper from a copy marked as downloaded and has the app update itself. It does not connect.
- On: the window shows both ends with their flags, and the mark between them agrees with "as programs do now" of `LAB=leak`.
- On: `python3 build/test/ports.py`. From a port that another program just used a lookup must get its answer, and other UDP
  must go the way it goes from a fresh one.
- On: a page opens in Chrome or the browser pane. curl is no proof: some lines let its greeting through and drop Chrome's.
- `curl https://www.cloudflare.com/cdn-cgi/trace` shows the server's country, and
  `dscacheutil -q host -a name www.youtube.com` a real address.
- On, with rules: `curl -s https://www.cloudflare.com/cdn-cgi/trace | grep ip=` shows the operator's address once the program `curl`
  skips the tunnel, and once Terminal does instead; blocked, `curl` ends at once with nothing. With Safari set to skip the tunnel that
  page shows the operator's address in Safari and the server's in Chrome: Safari leaves the network to a program of the system.
  A site that skips the tunnel, `cloudflare.com`, does it in every app. With "Everything else skips the tunnel" on and `gstatic.com`
  set to skip it too, Rah stays connected and still finds out when the config dies.
- On, with the program `curl` blocked, over IPv6 too: `curl -6 -m 9 --resolve 'www.cloudflare.com:443:[2606:4700::6810:7b60]'
  https://www.cloudflare.com/cdn-cgi/trace` ends at once with nothing. Without the rule it shows the server's address, also when the
  server has no IPv6: it goes by the name. At first Rah's own look at the sockets found no app over IPv6.
- On: the card has the lowest free number (`ifconfig -l`, "the virtual card is" in the log), also after off and on again. Firewall rules
  expect that.
- What finding the apps costs is in the log every five minutes: "apps looked for since", how many were not found and the longest
  look. On a busy Mac (M4, 740 programs, load 45 to 50, rules for five apps) a new connection waited 1 ms, with 120 at once 6 ms and 21
  at most. The longest look in five minutes took 12 and 66 ms, and of 5573 looks one found no app. While the core did the looking it was
  2 to 5, 24 and 54 ms, and the longest look 27 and 192 ms. Seconds mean that the whole Mac stood still: once it was out of swap, and
  the log said 10980 ms. macOS's own log (`/usr/bin/log show`) is nearly empty for such seconds.
- Off: `netstat -rn -f inet | grep 172.19.0` and `scutil --dns | grep 172.19.0` are both empty.
- Browsers only: `scutil --proxy` shows 127.0.0.1, `nscurl` leaves through the server, plain `curl` does not. Gone after Off.

## 6. Windows
Push. `.github/workflows/windows.yml` builds the installer on a real Windows machine, installs it, and
`build/test/drive.mjs` works its window: operators by address, helper, connect, both ends and the leak check, what sites see, names, UDP, a second person signed in, search, what is blocked, ping,
finding a config, a search over some configs, DNS, an extra tunnel, crash, resume, many subscriptions, browsers only, another program in the
helper's place, an update from the click to the connection after it, one that does not start, uninstall.
```bash
gh run watch -R behkha/rah --exit-status $(gh run list -R behkha/rah -L1 --json databaseId -q '.[0].databaseId')
gh run download -R behkha/rah -n report -D /tmp/rah-report
```
Read `report.txt` and look at two or three of the pictures. The same run leaves the installer as `Rah-Windows`.

## 7. Release
1. New pictures if the window has changed: `node docs/pictures.mjs`. New version number in `engine/helper.go` (`Version`), `build/rah.nsi` and `winres/winres.json`; the last one needs
   `go run github.com/tc-hib/go-winres@latest make --arch amd64`. Commit, push, wait for the run to pass, both jobs.
2. Build the Mac image from that same commit: `git status --short` is empty, then `GOMAXPROCS=6 ./build/mac.sh release`.
3. Take the installer of that run and publish exactly these two files. `dist/Rah for Windows/` holds private links.
```bash
gh run download -R behkha/rah -n Rah-Windows -D /tmp/rah-windows
gh release create vX.Y.Z -R behkha/rah --target $(git rev-parse HEAD) dist/Rah.dmg /tmp/rah-windows/Rah-Setup.exe
```
4. Download both from the links in the README, without signing in, and compare their checksums.
5. The app finds the release by itself: the tag must be `vX.Y.Z`, the release the latest one and no pre-release, and the two files
   must have exactly these names, because older copies ask for them. It shows the text of the release up to the paragraph that begins with
   "Install". Open an older copy, Settings, Check now, and take the update the way everybody does.

Not covered anywhere: a real change of operator, sleep and wake, IPv6-only networks, Windows 11 itself (the test machine is
Windows Server). Say "not verified" for those unless the owner tried them.

## Looking into a drop
```bash
python3 build/test/drop.py 12:00 12:10     # or a number of minutes back; five seconds
```
It puts Rah's own log beside what macOS wrote down. Read it in this order:
1. "line ... silent" or DHCP trouble: Wi-Fi, router or operator. Rah can only wait, and must be back seconds after the line.
2. "never answered ... while others were": a lookup went astray inside Rah. The name is a mark; its length helps to guess.
3. Neither: the log says which route was in use, how long pages took, what the core reported and why Rah moved.
4. The log breaks off without "Rah ends" and `crash.txt` is empty: the Mac may have been out of memory. macOS then stops one app after
   the other: `/usr/bin/log show --last 1h --predicate 'process == "kernel" AND eventMessage CONTAINS "swap exhaustion"'` names them.

The log is `rah.log` (before it `rah.1.log`) in `~/Library/Application Support/Rah`, on Windows in `%APPDATA%\Rah`. All well is one
line in five minutes. `PROGRAMS GET NO PAGE` means that Rah's own check is content and the computer is not: the check goes
through the local port, programs do not. A crash is put into the log at the next start. "gRPC 8443 1a2b" is the config whose key in
`state.json` starts that way. New lines go through `note`, which masks links, keys, IDs, servers and sites; a config's own name is
never written, it may be an address.
