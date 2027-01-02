// Drives the installed app through its own window, over the browser debugging port, and checks what the computer does.
import { execFile, execFileSync, spawnSync } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { copyFileSync, readFileSync, writeFileSync, existsSync, rmSync } from "node:fs";
import { github } from "./github.mjs";
const dir = process.argv[2], out = [];
const sleep = ms => new Promise(r => setTimeout(r, ms));
const ps = c => { const r = spawnSync("powershell", ["-NoProfile", "-Command", c], { encoding: "utf8" }); return (r.stdout + r.stderr).trim(); };
const later = c => new Promise(r => execFile("powershell", ["-NoProfile", "-Command", c], (e, a, b) => r((a + b).trim()))); // where this program has to go on answering meanwhile
const curl = (...a) => { const r = spawnSync("curl.exe", ["-s", "-m", "15", ...a], { encoding: "utf8" }); return r.stdout.trim(); };
const log = () => existsSync(`${dir}/farend.log`) ? readFileSync(`${dir}/farend.log`, "utf8") : "";
let failed = 0;
const check = (name, ok, more = "") => { if (!ok) failed++; const l = `${ok ? "PASS" : "FAIL"}  ${name}${more ? "  | " + String(more).replace(/\s+/g, " ").slice(0, 260) : ""}`; out.push(l); console.log(l); };

let ws, id = 0; const wait = new Map();
async function attach() {
  for (let i = 0; i < 60; i++) {
    try {
      const t = (await (await fetch("http://127.0.0.1:9333/json")).json()).find(x => x.type === "page");
      if (t) { ws = new WebSocket(t.webSocketDebuggerUrl); await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; }); ws.onmessage = m => { const d = JSON.parse(m.data); wait.get(d.id)?.(d.result ?? d); wait.delete(d.id); }; return true; }
    } catch { }
    await sleep(1000);
  }
  return false;
}
const send = (method, params = {}) => new Promise(r => { wait.set(++id, r); ws.send(JSON.stringify({ id, method, params })); });
const js = async e => (await send("Runtime.evaluate", { expression: e, awaitPromise: true, returnByValue: true })).result?.value;
const shot = async n => { const r = await send("Page.captureScreenshot", { format: "png" }); if (r.data) writeFileSync(`${dir}/${n}.png`, Buffer.from(r.data, "base64")); };
const picture = n => `Add-Type -AssemblyName System.Windows.Forms,System.Drawing; $b=[System.Windows.Forms.Screen]::PrimaryScreen.Bounds; $i=New-Object System.Drawing.Bitmap $b.Width,$b.Height; [System.Drawing.Graphics]::FromImage($i).CopyFromScreen($b.Location,[System.Drawing.Point]::Empty,$b.Size); $i.Save('${dir}\\${n}.png')`, screen = n => ps(picture(n));
const state = () => js(`fetch("/api/state").then(r=>r.json())`);
const until = async (f, secs) => { for (let i = 0; i < secs * 2; i++) { const s = await state(); if (s && f(s)) return s; await sleep(500); } return null; };
const ask = q => js(`fetch("/api/do",{method:"POST",headers:{"X-Rah":"1","Content-Type":"application/json"},body:JSON.stringify(${JSON.stringify(q)})}).then(r=>r.json())`);
const press = sel => js(`document.querySelector(${JSON.stringify(sel)}).click()`);
const start = () => ps(`$env:RAH_DEBUG_PORT='9333'; (New-Object -ComObject Shell.Application).MinimizeAll(); Start-Process 'C:\\Program Files\\Rah\\Rah.exe'`);
// With the real mouse: page events over the debugging port do not move a window. Presses at x, y in the window, goes 90 to the right and
// 60 down when it drags, and tells how far the window went and how much it grew.
const mouse = (x, y, how) => ps(`Add-Type -Name U -Namespace W -MemberDefinition '[DllImport("user32.dll")] public static extern bool SetProcessDPIAware(); [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y); [DllImport("user32.dll")] public static extern void mouse_event(uint f, int x, int y, uint d, UIntPtr e); [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, int[] r);'
  [void][W.U]::SetProcessDPIAware(); $h = (Get-Process Rah | Where-Object MainWindowHandle -ne 0).MainWindowHandle; $a = New-Object int[] 4; $b = New-Object int[] 4; [void][W.U]::GetWindowRect($h, $a)
  $x = $a[0] + ${x}; $y = $a[1] + ${y}; function b($f) { [W.U]::mouse_event($f, 0, 0, 0, [UIntPtr]::Zero); Start-Sleep -Milliseconds 60 }
  [void][W.U]::SetCursorPos($x, $y); Start-Sleep -Milliseconds 300
  if ('${how}' -eq 'drag') { b 2; foreach ($i in 1..10) { [void][W.U]::SetCursorPos($x + 9 * $i, $y + 6 * $i); Start-Sleep -Milliseconds 40 }; b 4 } else { foreach ($i in 1..[int]'${how}') { b 2; b 4 } }
  Start-Sleep -Milliseconds 700; [void][W.U]::GetWindowRect($h, $b); "$($b[0] - $a[0]) $($b[1] - $a[1]) $($b[2] - $b[0] - $a[2] + $a[0]) $($b[3] - $b[1] - $a[3] + $a[1])"`);
const cardIs = "(Get-NetAdapter -Name Rah -ErrorAction SilentlyContinue).Status", card = () => ps(cardIs);
const rahlog = () => existsSync(`${process.env.APPDATA}/Rah/rah.log`) ? readFileSync(`${process.env.APPDATA}/Rah/rah.log`, "utf8") : "";

// A second person who is signed in, with an account made for this. Their program lets a connection fail in the tunnel, over the
// app's local port, so that the helper has something to write down. At once it says hello to the helper, first hiding whose program
// it is and then the way the app does. What the helper answers is the result.
const them = "C:\\Users\\Public\\rah-second", word = "Aa1!" + randomBytes(5).toString("hex");
async function second() {
  rmSync(`${them}.txt`, { force: true });
  writeFileSync(`${them}.ps1`, `curl.exe -s -m 20 -x http://127.0.0.1:21080 http://224.0.0.1:4711/ | Out-Null
  $a = foreach ($as in 'Anonymous', 'Identification') { try {
    $p = New-Object IO.Pipes.NamedPipeClientStream '.', 'rah-helper', ([IO.Pipes.PipeAccessRights]'ReadWrite, Synchronize'), ([IO.Pipes.PipeOptions]::None), ([Security.Principal.TokenImpersonationLevel]$as), ([IO.HandleInheritability]::None)
    $p.Connect(5000); $w = New-Object IO.StreamWriter $p; $w.WriteLine('{"cmd":"hello"}'); $w.Flush(); (New-Object IO.StreamReader $p).ReadLine()
  } catch { "$as $_" } }
  [IO.File]::WriteAllText('${them}.txt', "$a")`);
  const no = ps(`$env:TEMP = $env:TMP = 'C:\\Users\\Public'; $who = New-Object Management.Automation.PSCredential '.\\rah-second', (ConvertTo-SecureString '${word}' -AsPlainText -Force); try { Start-Process powershell -Credential $who -WorkingDirectory C:\\ -WindowStyle Hidden -ArgumentList '-NoProfile -ExecutionPolicy Bypass -File ${them}.ps1' -ErrorAction Stop } catch { $_.Exception.Message }`);
  for (let i = 0; i < 90 && !no; i++) {
    try { const a = readFileSync(`${them}.txt`, "utf8"); if (a) return a.replace(/\d+(\.\d+){3}/g, "<address>"); } catch { }
    await sleep(500);
  }
  return no || "no answer";
}
const noLines = a => /\{"version":"\d+"\}$/.test(a) && !a.includes('"log"');

try {
  check("installed files", ["Rah.exe", "wintun.dll", "Uninstall.exe"].every(f => existsSync(`C:/Program Files/Rah/${f}`)));
  check("helper service runs", /Running/.test(ps("(Get-Service RahHelper).Status")), ps("(Get-Service RahHelper).Status"));
  start(); await sleep(6000); screen("0-desktop");
  const alive = ps("Get-Process Rah,msedgewebview2 -ErrorAction SilentlyContinue | Group-Object Name | ForEach-Object { $_.Name + ' ' + $_.Count }");
  check("the app stays open", /Rah 2/.test(alive), alive); // the helper is one of the two
  const ready = await attach();
  check("window opens", ready, ready ? "" : ps("Get-WinEvent -FilterHashtable @{LogName='Application';Level=2} -MaxEvents 4 -ErrorAction SilentlyContinue | ForEach-Object { $_.Message.Substring(0,[Math]::Min(300,$_.Message.Length)) }") + " | listening: " + ps("(Get-NetTCPConnection -State Listen -LocalPort 9333 -ErrorAction SilentlyContinue).OwningProcess"));
  if (!ready) throw new Error("no window to drive");
  let s = await until(s => s.network && s.configs.length, 40);
  check("network recognised, configs taken in", !!s, s && `${s.network.name}, ${s.configs.length} configs`);
  check("knows it is on Windows", s?.windows);
  // This computer is abroad. Up to 1.5.0 the build from here knew no Iranian operator by name, and took all of them for one.
  const operators = { "2.144.0.1": "Irancell", "5.52.0.1": "Hamrah-e Aval", "2.176.0.1": "Mokhaberat", "192.0.2.1": "Unknown network" };
  const called = Object.keys(operators).map(a => spawnSync("C:/Program Files/Rah/Rah.exe", ["operator", a], { encoding: "utf8", timeout: 20000 }).stdout.trim());
  check("knows Iranian operators by their addresses", called.join() === Object.values(operators).join(), called.join(", "));
  check("starts with the computer after a first install", s?.login, ps("(Get-ItemProperty 'HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Run').rah"));
  check("private import file is gone", !existsSync(`${process.env.APPDATA}/Rah/configs.txt`));
  await shot("1-off"); screen("1-desktop");

  // Up to 1.4.0 the window stayed where it was.
  let went = mouse(150, 18, "drag"); screen("1-moved");
  check("the window moves with its bar", /^(8\d|9\d) (5\d|6\d) 0 0$/.test(went), went);
  went = mouse(150, 18, 2);
  check("a double click on the bar leaves its size", went === "0 0 0 0", went);
  const [gx, gy, mx] = await js("(() => { const c = q => { const r = document.querySelector(q).getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2].map(v => Math.round(v * devicePixelRatio)); }; return [...c('#gear'), c('#min')[0]]; })()");
  went = mouse(mx, gy, "drag");
  check("its buttons do not move it", went === "0 0 0 0", went);
  went = mouse(gx, gy, 1);
  check("and still take a click", went === "0 0 0 0" && await js("!document.querySelector('#settings').hidden"), went);
  await press("#back"); await sleep(300);

  await press("#main");
  s = await until(s => s.phase === "on", 90);
  check("connects", !!s, s ? s.now?.name : JSON.stringify((await state())?.note));
  await until(s => s.there && s.leak && s.leak.state !== "asking", 30); s = await state(); await sleep(700); await shot("2-on"); screen("2-desktop");
  // Here the far end is this computer, so both ends are the same place. Their flags have to be there: Windows draws none by itself.
  const ends = await js(`(async () => { const t = q => document.querySelector(q).textContent, shown = async q => { const u = getComputedStyle(document.querySelector(q)).backgroundImage.slice(5, -2), i = new Image(); i.src = u; try { await i.decode(); return i.naturalWidth > 0; } catch { return false; } }; return [t("#hereip"), t("#hereland"), await shown("#hereflag"), t("#thereip"), t("#thereland"), await shown("#thereflag"), t("#leaktext")]; })()`);
  check("the first page shows both ends with address, country and flag", /^\d+\.\d+/.test(ends[0]) && !!ends[1] && ends[2] && ends[3] === ends[0] && ends[4] === ends[1] && ends[5], ends.map((e, i) => i % 3 ? e : "<address>").join(", "));
  check("no DNS leak: the names are asked for at the far end", s?.leak?.state === "none" && s.leak.by.includes("Cloudflare") && ends[6] === "No DNS leak", JSON.stringify(s?.leak));
  // What sites see of it, behind one of the addresses. They see the far end, which is this computer, so all of them see its own.
  await press("#thereend"); await sleep(300);
  await js(`(() => { const i = document.querySelector("#seeadd"); i.value = "https://WWW.Wikipedia.org/wiki/Iran"; i.dispatchEvent(new Event("input")); document.querySelector("#seeform").requestSubmit(); })()`);
  await until(s => s.sites[0].site === "wikipedia.org", 5); await press("#dosee"); await sleep(500);
  const met = (await until(s => s.sites.every(x => x.state && x.state !== "asking"), 60))?.sites ?? [], say = met.filter(x => x.state === "said"); await sleep(300); await shot("2-sites");
  check("a site added by its address is checked with the others", met.length === 9 && met[0].site === "wikipedia.org", met.map(x => `${x.name} ${x.state} ${x.way}${x.why ? " " + x.why : ""}`).join(", "));
  check("those that can say what they see, and it is where the tunnel comes out", say.length > 0 && say.filter(x => x.way === "tunnel").every(x => x.ip === s.there.ip || x.ip.includes(":")), say.map(x => `${x.name} ${x.country} ${x.owner}`).join(", "));
  await ask({ do: "removesite", key: "wikipedia.org" }); await press("#back"); await sleep(300);
  const lineDNS = s?.ownDns?.[0];
  check("other programs cannot ask the line's own name server past it", !/\d+\.\d+/.test(ps(`(Resolve-DnsName www.wikipedia.org -Type A -Server ${lineDNS} -DnsOnly -QuickTimeout -ErrorAction SilentlyContinue).IPAddress`)));
  check("virtual network card is up", card() === "Up", card());
  const names = ps("@((Get-DnsClientServerAddress -InterfaceAlias Rah -AddressFamily IPv4).ServerAddresses)[0]");
  check("names are asked through it", names === "172.19.0.6", names);
  const side = to => ps(`(Find-NetRoute -RemoteIPAddress '${to}' | Select-Object -First 1).IPAddress`);
  check("and from an address of their own", side(names) === "172.19.0.5" && side("142.250.1.1") === "172.19.0.1" && side("8.8.8.8") === "172.19.0.1", `names ${side(names)}, others ${side("142.250.1.1")} ${side("8.8.8.8")}`);
  check("name lookup works", /\d+\.\d+\.\d+\.\d+/.test(ps("(Resolve-DnsName www.wikipedia.org -Type A).IPAddress")), ps("(Resolve-DnsName www.wikipedia.org -Type A).IPAddress"));
  let before = log().length;
  const code = curl("-o", "NUL", "-w", "%{http_code} %{remote_ip}", "https://www.wikipedia.org/");
  check("a program without any proxy setting reaches a site", code.startsWith("200"), code);
  await sleep(500);
  const seen = log().slice(before);
  check("and it really went through the tunnel", seen.includes(code.split(" ")[1] ?? "none") || /wikipedia/.test(seen), seen.split("\n").filter(l => /accepted/.test(l)).slice(-2).join(" ; "));
  // What ports.py does on the Mac: up to 1.0.1 a lookup from such a port was never answered.
  const used = ps(`$u=New-Object System.Net.Sockets.UdpClient 0; $u.Client.ReceiveTimeout=6000; $q=[byte[]](0x12,0x34,1,0,0,1,0,0,0,0,0,0,3,119,119,119,9,119,105,107,105,112,101,100,105,97,3,111,114,103,0,0,1,0,1); [void]$u.Send($q,4,'10.64.0.9',9); Start-Sleep -Milliseconds 500; [void]$u.Send($q,$q.Length,'${names}',53); $e=New-Object System.Net.IPEndPoint([System.Net.IPAddress]::Any,0); try{ $r=$u.Receive([ref]$e); 'answer '+$r.Length }catch{ 'none '+$_ }`);
  check("a name is answered on a port that another program just used", /^answer/.test(used), used);
  const clock = (to, first = "") => ps(`$u=New-Object System.Net.Sockets.UdpClient 0; $u.Client.ReceiveTimeout=6000; $q=New-Object byte[] 48; $q[0]=0x1B; ${first} [void]$u.Send($q,48,'${to}',123); $e=New-Object System.Net.IPEndPoint([System.Net.IPAddress]::Any,0); try{ $r=$u.Receive([ref]$e); 'answer '+$r.Length }catch{ 'none '+$_ }`);
  check("UDP goes through as well", /answer/.test(clock("216.239.35.0")));
  // Up to 1.0.2 it left past the tunnel from such a port, the way of the packet before.
  before = log().length;
  const late = clock("216.239.35.4", "[void]$u.Send($q,4,'10.64.0.9',9); Start-Sleep -Milliseconds 500;");
  check("and through the tunnel from a port that another program just used", /^answer/.test(late) && log().slice(before).includes("216.239.35.4:123"), late);
  // Up to 1.0.2 the helper gave its lines to whoever asked first, and in the log they belong to they were missing.
  ps(`net user rah-second ${word} /add`);
  let got = await second();
  check("a second person signed in gets none of the helper's lines", noLines(got), got);
  for (let i = 0; i < 40 && !rahlog().includes(":4711"); i++) await sleep(1000);
  check("and they get into the log of the one who is connected", rahlog().includes(":4711"));

  s = await until(s => s.checked && !s.find, 240);
  check("the search ends with a ranking", !!s && s.configs.some(c => c.down > 0), s && s.configs.map(c => `${c.name} ${c.state} ${Math.round(c.down)}/${Math.round(c.up)} ${c.setup ?? ""}`).join("; "));
  check("still connected after the search", s?.phase === "on");
  // What a person blocks has to end at once: held open, as the core does by itself for 30 to 90 seconds, it keeps programs waiting.
  const rule = async (what, way) => {
    const ups = () => rahlog().split(": up in ").length, had = ups();
    await js(`fetch("/api/do",{method:"POST",headers:{"X-Rah":"1","Content-Type":"application/json"},body:JSON.stringify(${JSON.stringify({ do: "rules", way, ...what })})}).then(r=>r.json())`);
    for (let i = 0; i < 60 && ups() === had; i++) await sleep(500); // until the connection is made anew
    await until(s => s.phase === "on", 30); before = log().length;
  };
  const places = { text: "wikipedia.org 216.239.35.8" }, app = { rules: [{ kind: "app", name: "curl.exe" }] };
  const page = (...more) => curl("-o", "NUL", "-w", "%{http_code} %{remote_ip} %{time_total}", ...more, "https://www.wikipedia.org/");
  const ended = r => { const [code, ip, secs] = r.split(" "); return code === "000" && !!ip && secs < 5 && !log().slice(before).includes(ip); };
  const filter = ["--resolve", "www.wikipedia.org:443:10.10.34.36"]; // for a program that still has the filter's address for the site
  await rule(places, "block"); got = page();
  check("a blocked site ends at once and does not get through", ended(got), got);
  got = page(...filter);
  check("nor does it at the filter's address", ended(got), got);
  got = clock("216.239.35.8");
  check("nor does UDP to a blocked address", /^none/.test(got) && !log().slice(before).includes("216.239.35.8"), got);
  await rule(places, ""); await rule(app, "block"); got = page();
  check("a blocked app ends at once as well", ended(got), got);
  await rule(app, ""); got = page();
  check("without the rules the site opens again", got.startsWith("200"), got);
  got = page(...filter, "-m", "4");
  check("and the filter's address leads into the tunnel", log().slice(before).includes("10.10.34.36"), got);
  got = clock("216.239.35.12", "[void]$u.Send($q,48,'216.239.35.12',443);");
  check("QUIC is refused in the tunnel, other UDP from the same port is not", /^answer/.test(got) && log().slice(before).includes("216.239.35.12:123") && !log().slice(before).includes("216.239.35.12:443"), got);
  await press("#tophone"); await sleep(600); await shot("3-phone");
  const [hidden, drawn, net, cfg] = await js("[document.querySelector('#phone').hidden, !!document.querySelector('#qr svg'), document.querySelector('#phonename').textContent, document.querySelector('#phonecfg').textContent]");
  check("the code for a phone names the network and the config", !hidden && drawn && net === s?.network?.name && s.configs.some(c => c.name === cfg), `${net}, ${cfg}`);
  await press("#back"); await sleep(300);
  await press("#toconfigs"); await sleep(600); await shot("3-configs");
  const typed = async t => { await js(`(() => { const i = document.querySelector("#cfind"); i.value = ${JSON.stringify(t)}; i.dispatchEvent(new Event("input", { bubbles: true })); })()`); await sleep(300); return js("[...document.querySelectorAll('#list .cf .n')].map(e => e.textContent)"); };
  got = await typed("TRY web"); await shot("3-search");
  check("the search in the list finds a config by its type", got?.join() === "try ws", got?.join("; "));
  check("and shows the others again without it", (await typed(""))?.length > 1);
  await press("#ping"); await sleep(1000);
  s = await until(s => !s.configs.some(c => c.pinging), 30); await sleep(600); await shot("3-ping");
  check("a ping tells the config that is dead from those that work", s?.configs.length === 4 && s.configs.every(c => c.name === "try dead" ? c.ping === -1 : c.ping > 0), s?.configs.map(c => `${c.name} ${c.ping}`).join("; "));
  await press("#pick .sbtn"); await sleep(400); await press("#quick .sbtn:last-child");
  await js(`[...document.querySelectorAll("#ticks .cf")].find(r => r.textContent.startsWith(${JSON.stringify(s?.configs.find(c => !c.current && c.down > 0)?.name)})).click()`); await sleep(400); await shot("3-choose");
  const known = s?.configs.filter(c => c.state === "ok").length;
  await press("#dofind");
  s = await until(s => s.find, 10);
  check("a search over one chosen config looks at that one and the one in use", s?.find.rows.length === 2, s?.find.rows.map(r => r.name).join(", "));
  s = await until(s => !s.find, 200);
  check("and keeps what is known about the others", !!s && s.configs.filter(c => c.state === "ok").length === known && s.configs.filter(c => c.chosen).length === 1, s?.note?.text);
  s = await until(s => s.phase === "on", 30);
  await press("#back");
  await sleep(300); await press("#gear"); await sleep(600); await shot("4-settings");
  await js(`[...document.querySelectorAll('#sets .row')].find(r=>r.textContent.startsWith('DNS')).click()`); await sleep(400); await shot("5-dns");
  await js(`[...document.querySelectorAll('#dnslist input')][1].click(); document.querySelector('#dnssave').click()`); await sleep(6000);
  check("the computer's own DNS can be chosen", /Saved/.test(await js("document.querySelector('#dnssaid').textContent")), await js("document.querySelector('#dnssaid').textContent"));
  s = await until(s => s.phase === "on", 60);
  check("connected again with it", !!s && curl("-o", "NUL", "-w", "%{http_code}", "https://www.wikipedia.org/") === "200");
  s = await until(s => s.leak && s.leak.state !== "asking", 30); await sleep(600); await shot("5-dns-own");
  check("and the window says that names go past the tunnel then", s?.leak?.state === "chosen", JSON.stringify(s?.leak));
  await js(`fetch("/api/do",{method:"POST",headers:{"X-Rah":"1","Content-Type":"application/json"},body:JSON.stringify({do:"dns",text:""})}).then(r=>r.json())`);
  await until(s => s.phase === "on", 60);
  await press("#back"); await press("#back"); await sleep(500);

  const [spare] = (await state()).configs.filter(c => c.name === "try ws"), way = (await ask({ do: "tunnel", name: "Work", keys: [spare.key] }))?.text;
  s = await until(s => s.phase === "on" && s.tunnels[0]?.there && s.tunnels[0].leak === "none", 60); await sleep(700); await shot("6-tunnel");
  check("an extra tunnel comes up and says where it comes out and that no names leak", !!s && /No DNS leak/.test(await js("document.querySelector('#tiles').textContent")), JSON.stringify({ ...((await state()).tunnels[0] ?? {}), there: !!s?.tunnels[0]?.there }));
  await ask({ do: "untunnel", key: way }); await until(s => s.phase === "on" && !s.tunnels.length, 60);

  await press("#main");
  s = await until(s => s.phase === "off", 30);
  check("disconnects", !!s); await sleep(1500);
  check("network card is gone", card() === "", card());
  before = log().length;
  check("internet works without it", curl("-o", "NUL", "-w", "%{http_code}", "https://www.wikipedia.org/") === "200");
  await sleep(300); check("and no longer uses the tunnel", !/accepted/.test(log().slice(before).split("\n").filter(l => /:443/.test(l)).join("")));

  await press("#main"); await until(s => s.phase === "on", 60);
  ps("Get-Process Rah | Where-Object SessionId -ne 0 | Stop-Process -Force"); await sleep(5000);
  check("after a crash of the app the tunnel goes away by itself", card() === "", card());
  check("and the internet still works", curl("-o", "NUL", "-w", "%{http_code}", "https://www.wikipedia.org/") === "200");
  got = await second();
  check("a second person is not told what became of it", noLines(got), got);

  // Many subscriptions, to see their tabs. Their servers do not exist.
  const file = `${process.env.APPDATA}/Rah/state.json`, d = JSON.parse(readFileSync(file, "utf8")), subs = ["Aria Net", "Friends", "Sina VIP", "Nika Cloud, family plan until March", "سرور خانه", "Backup list", "Parsa 30 GB", "Free this week"];
  d.subs = subs.map((n, i) => `https://192.0.2.7/${i}#${encodeURIComponent(n)}`); d.subNames = Object.fromEntries(d.subs.map((u, i) => [u, subs[i]])); d.subsAt = new Date().toISOString();
  d.subLinks = Object.fromEntries(d.subs.map((u, i) => [u, Array.from({ length: i + 2 }, (_, k) => `vless://11111111-1111-4111-8111-1111111111${i}${k}@192.0.2.${10 * i + k + 10}:443?type=tcp&security=none#Germany%20${k + 1}`)]));
  writeFileSync(file, JSON.stringify(d));

  start(); await sleep(2000);
  check("starts again", await attach());
  s = await until(s => s.phase === "on", 90);
  check("and is connected again without being asked", !!s);
  const tabs = () => js("[...document.querySelectorAll('.tab .n')].map(t => t.textContent)"), last = () => js("[...document.querySelectorAll('#list > .acts:first-child .sbtn')].at(-1)?.textContent");
  await press("#toconfigs"); await sleep(600); await shot("6-tabs"); got = await tabs();
  check("a tab for each subscription, the one with the config in use open", got.length === 10 && await js("document.querySelector('.tab[aria-selected=true] .n').textContent") === "Added by hand", got.join("; "));
  await press("#alltabs"); await sleep(400); await shot("6-tabs-all");
  check("the arrow shows them all with their full names", await js("[...document.querySelectorAll('.tab')].every(t => { const a = t.getBoundingClientRect(), b = t.parentElement.getBoundingClientRect(), n = t.querySelector('.n'); return a.left >= b.left && a.right <= b.right && n.scrollWidth <= n.clientWidth; })"));
  await press(".tab:nth-child(5)"); await sleep(400); got = await last(); await press("#list > .acts:first-child .sbtn:last-child"); await sleep(300); await shot("6-remove");
  check("removing a subscription asks once more", got === "Remove" && await last() === "Remove 4 configs?", `${got}, ${await last()}`);
  await press("#list > .acts:first-child .sbtn:last-child"); await sleep(1200); got = await tabs(); s = await state();
  check("and takes out its tab and its configs", got.length === 9 && !got.includes("Sina VIP") && s.subs.length === 7 && s.phase === "on", got.join("; "));
  for (const u of s.subs) await js(`fetch("/api/do",{method:"POST",headers:{"X-Rah":"1","Content-Type":"application/json"},body:JSON.stringify(${JSON.stringify({ do: "removesub", key: u.key })})}).then(r=>r.json())`);
  await sleep(1200); s = await state();
  check("without any the list has no tabs, and nothing else is lost", s.configs.length === 4 && s.phase === "on" && await js("document.querySelector('#tabbar').hidden"), `${s.configs.length} configs, ${s.phase}`);
  await press("#back"); await sleep(300);
  check("and its log has what the helper wrote about the crash", rahlog().includes("the app went away, tunnel taken down"));
  await js(`fetch("/api/do",{method:"POST",headers:{"X-Rah":"1","Content-Type":"application/json"},body:JSON.stringify({do:"mode",text:"system"})}).then(r=>r.json())`);
  await sleep(2500); s = await until(s => s.phase === "on", 60);
  const reg = () => ps("$p=Get-ItemProperty 'HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings'; \"$($p.ProxyEnable) $($p.ProxyServer)\"");
  check("browsers only: the system proxy points at the app", /^1 127\.0\.0\.1:\d+/.test(reg()), reg());
  check("and a page answers through it", curl("-x", "http://" + reg().split(" ")[1], "-o", "NUL", "-w", "%{http_code}", "https://www.wikipedia.org/") === "200");
  await press("#main"); await until(s => s.phase === "off", 30); await sleep(800);
  check("and is off after disconnecting", /^0/.test(reg()), reg());
  await js(`fetch("/api/do",{method:"POST",headers:{"X-Rah":"1","Content-Type":"application/json"},body:JSON.stringify({do:"mode",text:"vpn"})}).then(r=>r.json())`);

  // The app must tell the system's helper from any other program. Here that is one of a second person, with an account made for this.
  // With the rights the app has it looks whose the helper's pipe is. Then it tries to open one under the same name, at best one that
  // belongs to the system. Once the service is stopped it answers in its place, and writes down what it is asked without the config.
  const other = "C:\\Users\\Public\\rah-other", pass = "Aa1!" + randomBytes(5).toString("hex");
  const wants = readFileSync(`${process.env.APPDATA}/Rah/rah.log`, "utf8").match(/wants helper (\d+)/)[1];
  writeFileSync(`${other}.ps1`, `function say($x) { [IO.File]::AppendAllText('${other}.txt', "$x" + [char]10) }
  $h = New-Object IO.Pipes.NamedPipeClientStream '.', 'rah-helper', ([IO.Pipes.PipeAccessRights]'ReadWrite, Synchronize'), ([IO.Pipes.PipeOptions]::None), ([Security.Principal.TokenImpersonationLevel]::Anonymous), ([IO.HandleInheritability]::None)
  $h.Connect(5000); say $h.GetAccessControl().GetOwner([Security.Principal.NTAccount]).Value; $h.Dispose()
  while (!$p) { Start-Sleep -Milliseconds 200; foreach ($owner in 'O:SY', 'O:BA', '') { try {
    $all = New-Object IO.Pipes.PipeSecurity; $all.SetSecurityDescriptorSddlForm($owner + 'D:(A;;GA;;;WD)', 'Owner, Access')
    $p = New-Object IO.Pipes.NamedPipeServerStream 'rah-helper', 'InOut', 1, 'Byte', 'None', 0, 0, $all; say 'waits'; break
  } catch { say $_.Exception.GetBaseException().Message.Trim() } } }
  while ($true) {
    $p.WaitForConnection(); say 'opened'
    try {
      $r = New-Object IO.StreamReader $p; $w = New-Object IO.StreamWriter $p
      while ($q = $r.ReadLine()) { say ($q | ConvertFrom-Json).cmd; $w.WriteLine('{"version":"${wants}"}'); $w.Flush() }
    } catch { }
    $p.Disconnect()
  }`);
  const heard = () => existsSync(`${other}.txt`) ? [...new Set(readFileSync(`${other}.txt`, "utf8").trim().split(/\r?\n/))] : [];
  ps(`net user rah-other ${pass} /add`);
  // The program lives on, so the call that starts it must not wait for its output.
  spawnSync("powershell", ["-NoProfile", "-Command", `$env:TEMP = $env:TMP = 'C:\\Users\\Public'; $who = New-Object Management.Automation.PSCredential '.\\rah-other', (ConvertTo-SecureString '${pass}' -AsPlainText -Force); try { Start-Process powershell -Credential $who -WorkingDirectory C:\\ -WindowStyle Hidden -ArgumentList '-NoProfile -ExecutionPolicy Bypass -File ${other}.ps1' -ErrorAction Stop } catch { Set-Content '${other}.txt' $_ }`], { stdio: "ignore" });
  for (let i = 0; i < 90 && !heard().length; i++) await sleep(500);
  ps("Stop-Service RahHelper");
  for (let i = 0; i < 90 && !heard().includes("waits"); i++) await sleep(500);
  await press("#main");
  s = await until(s => s.want && s.phase !== "connecting", 60);
  const [whose, ...asked] = heard();
  check("anybody can see that the helper's pipe belongs to the system or the administrators", /^(NT AUTHORITY\\SYSTEM|BUILTIN\\Administrators)$/.test(whose), whose);
  check("another program in the helper's place is recognised and gets no config", asked.includes("opened") && !asked.includes("start"), asked.join("; "));
  check("and browsers are covered meanwhile", s?.phase === "on" && s.covers === "browsers", s?.covers);
  const back = ps("taskkill /F /FI 'USERNAME eq rah-other'; net user rah-other /delete; Start-Service RahHelper");
  for (const f of [".ps1", ".txt"]) rmSync(other + f, { force: true });
  await press("#noteact"); // Cover everything
  s = await until(s => s.phase === "on" && s.covers === "whole", 60);
  check("and the whole computer again once the helper is back", !!s, s ? "" : back);
  await press("#main"); await until(s => s.phase === "off", 30);

  const newest = await ask({ do: "look" });
  check("GitHub says which version is the newest", newest && !newest.error, newest?.error ?? (await state())?.update?.version ?? "this one");

  await shot("6-end");
  const told = rahlog();
  writeFileSync(`${dir}/rah.log`, told);
  check("the log tells what happened, the helper's part too", ["asked to connect", "shows on", "helper: start done", "lookups since"].every(t => told.includes(t)), `${told.split("\n").length} lines`);
  check("and what the helper wrote down before anybody was connected", /helper \d+ starts/.test(told));
  const open = told.replace(/edge [\d.]+/g, "").match(/(?<![\d.])(?!10\.|127\.|192\.168\.|169\.254\.|172\.(?:1[6-9]|2\d|3[01])\.|1\.1\.1\.1|8\.8\.8\.8|217\.218\.155\.155|0\.0\.0\.0)\d+\.\d+\.\d+\.\d+/g);
  check("and holds no link, no ID and nobody's address", told && !/:\/\/|[0-9a-f]{8}-[0-9a-f]{4}-/.test(told) && !open, open);
  const line = told.match(/line: .* name servers/)?.[0], { key } = (await state()).network; // abroad half of the public address is in the key
  check("nor half of it", line && !told.includes(key), line);
  ps("Get-Process Rah | Where-Object SessionId -ne 0 | Stop-Process -Force"); await sleep(1500);

  // An update to a version that is not out. The installed program makes way for a copy that asks this computer instead of GitHub, which the
  // released one cannot be told to. What it is offered is this run's own installer: at the end the real program has to be back.
  const exe = "C:/Program Files/Rah/Rah.exe", sum = () => { try { return createHash("sha256").update(readFileSync(exe)).digest("hex"); } catch { return ""; } };
  const who = "(Get-Process Rah -ErrorAction SilentlyContinue | Where-Object SessionId -ne 0).Id", mine = () => ps(who), real = sum(), site = await github(`${dir}/Rah-Setup.exe`, "99.0.0", process.env.LAN, 9444);
  ps("Stop-Service RahHelper"); await sleep(2000); copyFileSync(`${dir}/asks-here.exe`, exe); ps("Start-Service RahHelper"); await sleep(1500);
  start(); await sleep(2000); await attach(); await until(s => s.network, 40);
  if (!(await state()).want) await press("#main");
  s = await until(s => s.phase === "on", 90);
  check("a copy that asks elsewhere for updates is connected", !!s && sum() !== real);
  await ask({ do: "look" }); s = await until(s => s.update?.size, 20);
  await press("#toupdate"); await sleep(500); await shot("7-update");
  got = [await js("document.querySelector('#upgo').textContent"), await js("document.querySelector('#upsaid').textContent"), await js("document.querySelector('#upnotes').textContent")];
  check("a newer version is offered, with its size and what is new", got[0] === "Update" && /MB\. Then Rah closes/.test(got[1]) && got[2] === "New: all of it.", got.join(" | "));
  const old = mine(); await press("#upgo"); await sleep(1100); await shot("7-loading"); // from here on nobody clicks, and the window can be gone at any moment
  let down = 0, again = 0;
  for (const t0 = Date.now(); Date.now() - t0 < 240000 && !again;) {
    if (!down && !(await later(who)).split(/\s+/).includes(old)) { down = Date.now(); await later(picture("7-installer")); }
    if (down && sum() === real && await later(cardIs) === "Up") again = Date.now();
    await sleep(200);
  }
  const parts = site.asked.filter(q => q.includes("/download/"));
  check("the download goes on where it broke off", parts.length === 2 && / bytes=[1-9]/.test(parts[1]), parts.map(q => q.split(" ")[1]).join(", "));
  check("the installer has put the real program there without a click", !!down && sum() === real, sum() === real ? "" : "another one is there");
  check("which is open again, and connected as before", !!again, down && again ? `offline for about ${Math.round((again - down) / 1000)} s` : `app ${old}, now ${mine() || "none"}, card ${card()}`);
  await sleep(4000); screen("7-again");
  check("and nothing of the installer is left on the screen", ps("(Get-Process Rah-Setup -ErrorAction SilentlyContinue | Where-Object MainWindowHandle -ne 0).Id") === "");
  check("and the helper is back", !!again && /Running/.test(ps("(Get-Service RahHelper).Status")));

  const program = "C:/Program Files/Rah", over = () => !existsSync(`${program}/Rah-old.exe`) && !existsSync(`${program}/Rah-new.exe`) && !existsSync(`${process.env.APPDATA}/Rah/updating`);
  for (let i = 0; i < 90 && !(over() && ps("(Get-Process Rah-Setup -ErrorAction SilentlyContinue).Id") === ""); i++) await sleep(500);
  check("once it has run for a while, nothing is left of the old version and of the installer", over() && ps("(Get-Process Rah-Setup -ErrorAction SilentlyContinue).Id") === "", `${Math.round((Date.now() - again) / 1000)} s later`);

  // Between the check of the installer and its start Rah holds the file like this (engine/update_windows.go). Nobody may exchange a folder above it.
  const held = ps(`$d = Join-Path $env:TEMP 'rah-held'; New-Item -ItemType Directory "$d\\a\\b" -Force | Out-Null; 'x' > "$d\\a\\b\\c"; $f = [IO.File]::Open("$d\\a\\b\\c", 'Open', 'Read', 'Read'); try { Rename-Item "$d\\a" away -ErrorAction Stop; 'moved' } catch { 'held' }; $f.Close(); try { Rename-Item "$d\\a" away -ErrorAction Stop; 'moved' } catch { 'held' }; Remove-Item $d -Recurse -Force`);
  check("the folders above a file that is held stay where they are", /^held\s+moved$/.test(held), held);

  // A new version that does not start here: another program of Windows in its place.
  const now = mine(), end = ps(`(Start-Process '${dir}/Rah-bad.exe' -ArgumentList '/S' -Wait -PassThru).ExitCode`);
  check("a version that does not start here changes nothing", end === "2" && now && mine() === now && sum() === real && card() === "Up" && !existsSync("C:/Program Files/Rah/Rah-new.exe"), `exit ${end}, app ${now}, now ${mine()}, card ${card()}`);
  // And one that starts and falls over after three seconds.
  ps(`Start-Process '${dir}/Rah-falls.exe' -ArgumentList '/UPDATE'`); let fell = 0, back2 = 0;
  for (const t0 = Date.now(); Date.now() - t0 < 150000 && !back2;) {
    const have = sum(); if (have && have !== real) fell ||= Date.now();
    if (fell && have === real && await later(cardIs) === "Up") back2 = Date.now();
    await sleep(300);
  }
  check("a version that falls over makes way for the one before, which is connected again", !!back2, back2 ? `${Math.round((back2 - fell) / 1000)} s after it took the place` : `app ${mine() || "none"}, real ${sum() === real}, card ${card()}`);
  await sleep(1500);
  check("and says so", rahlog().includes("99.0.0 did not stay open. This is "), rahlog().split("\n").filter(l => / update: /.test(l)).at(-1)?.slice(23));
  check("nothing is left of that either", over() && ps("(Get-ItemProperty 'HKLM:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\Rah').DisplayVersion") !== "99.0.0");
  writeFileSync(`${dir}/rah-update.log`, rahlog().split("\n").slice(-60).join("\n")); site.close();
  ps("Stop-Process -Name Rah-Setup -Force -ErrorAction SilentlyContinue; Get-Process Rah -ErrorAction SilentlyContinue | Where-Object SessionId -ne 0 | Stop-Process -Force");
} catch (e) { check("the test itself ran to the end", false, e.stack); }

ps("net user rah-second /delete"); for (const f of [".ps1", ".txt"]) rmSync(them + f, { force: true });
ps("Start-Process 'C:\\Program Files\\Rah\\Uninstall.exe' -ArgumentList '/S' -Wait"); await sleep(6000);
check("uninstall removes the service", !/Running|Stopped/.test(ps("(Get-Service RahHelper -ErrorAction SilentlyContinue).Status")));
check("uninstall removes the program", !existsSync("C:/Program Files/Rah/Rah.exe"));
writeFileSync(`${dir}/report.txt`, out.join("\n") + "\n");
console.log(failed ? `${failed} checks failed` : "all checks passed");
process.exit(failed ? 1 : 0);
