<img src="icons/app.png" width="96" align="right" alt="Rah’s logo: an R whose leg is a lit road">

# Rah

Rah connects a Mac or a Windows 11 computer through your own proxy configs. It sees which operator you are on, tries every
config with the settings that suit it there, connects with the fastest and remembers it. On another network it does the
same again by itself.

![Rah connected on Irancell, from Iran to Germany without a DNS leak, and its configs in tabs with speeds and pings. All of it is an example.](docs/window.png)

Rah comes without a server. You need a config link (`vless`, `vmess`, `trojan`, `hysteria2` or `ss`) or the `https://`
address of a subscription, from a server of your own or from someone who shares theirs with you.

## Download

| | |
|---|---|
| **Windows 11** | [Rah-Setup.exe](https://github.com/behkha/rah/releases/latest/download/Rah-Setup.exe) |
| **Mac**, macOS 13 or later, Apple or Intel chip | [Rah.dmg](https://github.com/behkha/rah/releases/latest/download/Rah.dmg) |

Rah has no paid Apple or Microsoft signature, so both systems warn you the first time.

### Windows

1. Open `Rah-Setup.exe`. If a blue window says that Windows protected your PC, click **More info**, then **Run anyway**.
2. Say yes when Windows asks for permission, then click **Finish**. From now on Rah starts with the computer; you can turn
   that off in its settings.

On some computers Smart App Control blocks every app without a signature and has no "Run anyway". Rah runs there only with
Smart App Control turned off (Windows Security, App & browser control), which removes that protection for all apps.

### Mac

1. Open `Rah.dmg` and drag Rah to Applications.
2. Open Rah from Applications. macOS says it cannot check the app: click **Done**.
3. Open System Settings, Privacy & Security, scroll down and click **Open Anyway**. The button is there for about an hour.
   Enter your password and open Rah.

## First connection

1. Turn off any other VPN app.
2. Click **Add configs** and paste your links, all at once if you like.
3. Click **Connect**. On a Mac, macOS asks for your password, so that Rah can cover the whole computer. It asks again only
   when an update changes that part.

Rah goes online with the first config that gets through and looks for a faster one while you use it. That takes about
15 seconds and downloads test files, so think twice on expensive mobile data; **Stop looking** ends it.

Closing the window leaves the connection on. Rah stays in the menu bar on a Mac and by the clock on Windows.

## What the first page tells

- **Two addresses with a line between them:** on the left your own, as your operator gave it to you, on the right the one sites see while
  you are connected. Each has its country and flag. A click on one leads to [what sites see](#what-sites-see).
- **The mark on the line** says who hears which sites you look up. Click it for whose servers answered, and to check again.
  - *No DNS leak*: nobody on your line does.
  - *DNS leak*: your operator's servers were asked, past the tunnel. **Connect again** mostly ends it. Another VPN app that is on can be the
    cause as well.
  - *DNS skips the tunnel*: you chose a DNS server of your own that is reached past the tunnel, so your operator can read along. With **DNS**
    on **Automatic** it cannot.
  - *DNS goes past Rah*: no server of your operator was asked, but this computer does not ask Rah either. Another VPN app or a setting of the
    system sends the names elsewhere, and your operator may read them on the way.
  - *DNS not checked*: the services that can tell gave no answer.
- In the mode **System Proxy** the mark speaks of browsers only, and in **Proxy** there is none: each program looks names up its own way.
- Names of Iranian sites, and of sites you sent past the tunnel yourself, are looked up on your own line, like the sites themselves.

## What sites see

![What eight sites see: the server's address in Germany, and the own one on an Iranian site. The addresses are examples.](docs/sites.png)

Add as many sites as you like and click **Check**. Every row tells the country and the address that site sees, and whose address it is: your
operator’s, or that of the company your server stands at. It holds for the programs that Rah covers, without those that have a rule of their
own.

- *Sees*: the site says so itself. Those behind Cloudflare can, about one in four.
- *Should see*: the others do not tell. Rah knows it from the way your traffic to them takes. Click a row for that way.
- *Your DNS server leads it to …*: some name servers, made for sites that shut Iran out, answer with an address of their own and carry your
  traffic from there. Rah cannot tell what the site sees then. With **DNS** on **Automatic** it goes through the tunnel like all others.
- In the mode **Proxy** a program that looks names up itself, as with `socks5://`, can reach a site another way than one that leaves the name
  to the proxy, as with `socks5h://`. The rows are about the first kind. Where the second goes elsewhere, a click on the row says so.
- Browsers also tell every site your clock and your languages, whatever way you take. A clock in Tehran beside an address in Germany stands
  out, and the page says so.
- The check opens one page at each site and looks up its name, so the sites on the list know that somebody asked. Without a connection your
  operator can see which ones.

## Many configs

![A search among the configs of six subscriptions, and the choice of what to test. The configs are examples.](docs/groups.png)

- **All configs** gives every subscription a tab, or every country or type. The arrow at the end of the row shows all tabs at
  once. The country comes from the config’s name.
- **Search** finds configs by name, country, type or subscription, in all tabs at once. Several words narrow it down: `germany grpc`. Just
  start typing on that page. **Ping** and **Find the best of these** then take what was found.
- **Ping** shows within seconds which configs answer and how long the way there and back is: of the open tab or of a single
  one. It says nothing about speed, and one that does not answer may still work: only a search tries every setting.
- **Mode**, in the settings: **VPN** covers every app. **System Proxy** covers browsers and other apps that follow the system's proxy.
  **Proxy** changes nothing on the computer: you enter its address in the programs that should use it, `socks5://127.0.0.1:21080` for
  example. It can be SOCKS5 or HTTP, ask for a password, and be open to other devices on your network.
- **Find the best** asks which configs to test. One tick takes a whole subscription, and the fewer you take, the sooner it is
  done. Rah remembers the choice and keeps to it when it looks again by itself. If none of them gets through on a network, it
  offers the others there. While Rah is testing a long list, **Choose configs** on the first page cuts it down.
- **Deep**, beside **Usual** on that page, is a second way to look, for days when nearly everything is shut. It first tries up to 1,600
  Cloudflare addresses, those of well-known sites before all others, until it has some that are open, and then tests your configs over
  them. Rah never does that by itself.
- A subscription has the name its provider gave it. To choose one yourself, put it behind the address: `https://…#My name`.
  **Remove** on its tab takes it out again, with its configs. If you are connected through it, Rah moves to another one.

## Apps and sites

**Apps and sites** in the settings sends an app, a site or an address its own way: through the tunnel, through another one, past
it, or nowhere. Each way is a group. Add to it what should go there, or click an app or a site to move it to another group.

- **New tunnel** makes one beside the main tunnel, up to four. Give it a name and tick its configs: on each network it uses the
  best of them, by the results of the searches, and moves to the next when one dies. With one tick it always uses that one.
  Configs you left out of the searches have no results and count last.
  Two configs of the same server show sites the same address.
- Every extra tunnel has a field of its own on the first page, with the country it comes out in and whether its names leak: those of its
  sites are looked up inside it, those of its apps like everybody else's. When it finds no way through, its apps and sites have no
  internet until it does, so that nothing turns up from another address. **Use the main tunnel** helps out for the time being,
  and **If a tunnel fails, use the main one** in the settings does so always.
- An extra tunnel only runs while the main one is connected, and refuses HTTP/3, so that browsers take the quicker way at once.
  Its sites are looked up through it, or through the main one where that gets no answer. An app’s names are looked up like everything else.
- A tunnel that is removed leaves its apps and sites to the main one.

- A site counts with everything under it: a rule for `example.com` holds for `mail.example.com` too, unless that has one of its
  own. Addresses can be ranges, like `10.8.0.0/16`.
- A rule for a site or an address counts before one for an app. Only a blocked app is blocked wherever it goes.
- **Everything else skips the tunnel** turns it round: then only the apps and sites you chose use it.
- Iranian sites skip the tunnel also for an app that uses it. Give such a site a rule of its own, or turn that off.
- Rah knows an app by its name, so a rule holds after an update. A program that is not in the list can be typed in: `ssh`, or
  `curl`. On a Mac type the name Activity Monitor shows, `Python` for `python3`. A rule for Terminal is also for what you start there.
- A site is known by its name in the request. Programs that send none, `ssh` for example, only follow rules for apps and addresses.
- In the mode **System Proxy** only browsers and similar apps follow the rules, in **Proxy** only programs that use the proxy.
- Names are looked up through the tunnel, so sites with servers all over the world may answer an app that skips it from far away.
  **DNS**, **This computer’s own** changes that. A site with a rule to skip the tunnel is looked up on your own line anyway.
- Each change renews the connection, and downloads that are running break off.

## Good to know

- For your phone, click the code sign beside the config’s name and scan the code with the phone’s own app, V2Box 10.2 on an
  iPhone for example. It holds the config with everything Rah found for this network, so use it on the same network and scan
  a new one on another.
- Some operators drop what you send to a server, all of it or three packets in ten, so that uploads stand still. Pings mostly get through.
  A `hysteria2` link that names Xray’s `xicmp` in its settings (`fm`) travels inside them, and Rah shows it as ICMP. It needs a server that
  is set up for that. On Windows it also needs the permission Rah asks for to cover the whole computer.
- Where a line is cut off from the world and only sites in Iran answer, Rah still tries every config that leads to a server of its own,
  not through Cloudflare. Some get through even then. For the others the big button says **Deep scan**: it looks for Cloudflare addresses
  that are still open and connects over the best of them. If none is, it goes on with the configs that need none.
- Name lookups are the last thing to be cut off. A `vless` link over `kcp` that names Xray’s `xdns` in its settings (`fm`) travels inside
  them, and Rah shows it as DNS. It carries a few Mbit/s, enough for messages and pages, so Rah uses it only while no other config gets
  through. It needs a server that is in charge of a zone of your own.
- Iranian sites skip the tunnel. You can change that in the settings.
- Your links stay on your computer. Rah has no account and collects nothing.
- Rah asks Cloudflare for your public address to see which operator you are on, and public DNS servers for names. Speed is
  measured through your configs, with test files from CacheFly, Google, kernel.org and Mozilla and uploads to Cloudflare.
  While it is connected it opens an empty page at Google every 15 seconds, and once a minute one at Google or Cloudflare,
  to see that the connection works. A ping opens that page at Google through each config. After
  connecting, and when you look at the window later on, it asks Cloudflare through the tunnel where it comes out, looks up a made-up name
  and asks bash.ws, or else ip-api.com, whose servers came with the question. Whose address a site sees it looks up in Team Cymru’s public
  list, over Cloudflare’s name servers, or without a connection over Google’s, unencrypted. Once a day it asks GitHub for the
  newest version of itself, through your config while it is connected. Each extra tunnel is checked the same way every 15 seconds.
- If the connection drops or a site stays dead, `rah.log` in the folder of your links (see [Remove it](#remove-it)) says what
  happened. It holds no links, keys, server addresses or visited sites, so you can send it to whoever helps you.
- A config link works like a password. Never post one, not even in an issue here.
- When a newer version is out, **Update** appears at the top. It shows what is new. One more click does the rest: Rah downloads it, goes on
  where a download broke off, compares the file with the fingerprint GitHub has for it, takes its own place and opens again, connected as
  before. You are offline for about ten seconds, and Windows asks for permission once. Your configs stay. A new version has to start on your
  computer before the old one makes way for it, and one that falls over in its first moments gives the place back. You can turn the looking
  off in the settings.

## Remove it

**Windows:** Settings, Apps, Installed apps, Rah, Uninstall. Your links stay in `%APPDATA%\Rah` until you delete that folder.

**Mac:** disconnect, run this in Terminal to remove the part that covers the whole computer, then quit Rah and move it
to the Trash. Your links stay in `~/Library/Application Support/Rah` until you delete that folder.

```bash
/Applications/Rah.app/Contents/MacOS/Rah remove-helper
```

## Code

- `engine/` everything but the window. Xray-core is built in as a library.
  - `link.go`, `setup.go`, `outbound.go`: what a link says, which settings to try on it, what the core gets.
  - `echo*.go`, `lookup.go`: carrying a config inside pings, and inside name lookups.
  - `measure.go`, `search.go`, `find.go`: one trial, a whole search, searches beside a running connection and what they look at.
  - `ping.go`: whether configs answer, and how long the way is.
  - `update*.go`: a newer version of the app, from the question to taking this one's place.
  - `outside.go`, `sites.go`: where a connection comes out, who hears the names, and what single sites see.
  - `app.go`, `keep.go`, `live.go`: following the network, holding the connection to what the person wants, the tunnel.
  - `rules.go`, `owner*.go`: apps, sites and addresses with a way of their own, and which app a connection is from.
  - `extra.go`: tunnels beside the main one, from the wish to the check whether pages come through.
  - `names*.go`, `sysproxy_*.go`, `store.go`, `api.go`: DNS, browsers only, saved results, what the window asks for.
  - `log.go`: what goes into the log, and what is taken out of it first.
- `engine/helper*.go` the part that carries the whole computer's traffic. It runs with system rights, takes links,
  addresses, setups and the rules, and builds the core's config itself. Raise `helperVersion` when it changes.
- `ui/` the window: plain HTML, CSS and JavaScript, no build step.
- `main.go` window, tray icon, start at login (Wails v3).
- `cmd/icons` draws the logo in every size: `go run ./cmd/icons`.

Build for this Mac: `build/mac.sh`, result in `dist/Rah.app`. For every Mac, with the disk image: `build/mac.sh release`.
The Windows installer is built and tried out by `.github/workflows/windows.yml` on every push; `build/test/drive.mjs` is
the test, `cmd/farend` its throwaway server and `build/test/github.mjs` the pretend GitHub its update comes from. After a change to `go.mod` run `build/licenses.sh`.

How to check a change and how to release: `.claude/skills/verify/SKILL.md`. The pictures here come from `node docs/pictures.mjs`.

A `configs.txt` beside the app (Mac) or beside the installer (Windows) is taken in at the first start. Never commit one.

## Licence

[MIT](LICENSE). Rah uses Xray-core (MPL-2.0), Wails (MIT), Wintun (its own licence, in the installer), qrcode-generator
(MIT), circle-flags (MIT) and the IP-to-operator table of iptoasn.com (public domain). All of them, with their licences:
[THIRD-PARTY-LICENSES.txt](THIRD-PARTY-LICENSES.txt).
