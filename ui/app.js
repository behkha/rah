// The window. It shows the engine's state and sends commands; it decides nothing itself.
"use strict";
{
const $ = id => document.getElementById(id);
const el = (tag, cls, ...kids) => { const e = document.createElement(tag); if (cls) e.className = cls; e.append(...kids); return e; };
const icon = name => { const s = document.createElementNS("http://www.w3.org/2000/svg", "svg"), u = document.createElementNS("http://www.w3.org/2000/svg", "use"); s.setAttribute("class", "ic"); s.setAttribute("aria-hidden", "true"); u.setAttribute("href", `#${name}-i`); s.append(u); return s; };
const button = (cls, text, run) => { const b = el("button", cls, text); b.onclick = run; return b; };
const text = (id, t) => { if ($(id).textContent !== t) $(id).textContent = t; };
const big = (id, t) => { text(id, t); $(id).classList.toggle("long", t.length > 11); };
const use = (id, name) => $(id).setAttribute("href", `#${name}-i`);
const told = (cls, ic, words) => { const e = el("div", "row"), s = el("span", cls); s.append(icon(ic)); e.append(s, el("span", "", words)); return e; };
const toggle = (words, on, run) => { const l = el("label", "row"), i = el("input", "tgl"); i.type = "checkbox"; i.checked = on; i.onchange = () => run(i.checked); l.style.color = "inherit"; l.append(el("span", "", words), i); return l; };

let S = null, page = "home", back = [], opened = "", netKey = "", adding = false, noteTimer = 0;

async function call(path, body) {
  const r = await fetch(path, body ? { method: "POST", headers: { "Content-Type": "application/json", "X-Rah": "1" }, body: JSON.stringify(body) } : {});
  if (!r.ok) throw new Error(`${path}: ${r.status}`);
  return r.json();
}
const act = async (cmd, more) => { const r = await call("/api/do", { do: cmd, ...more }); refresh(); return r; };

// ---- colours: text on a network's colour is black or white, whichever reads better ----
const lum = hex => { const [r, g, b] = [1, 3, 5].map(i => { const v = parseInt(hex.slice(i, i + 2), 16) / 255; return v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4; }); return .2126 * r + .7152 * g + .0722 * b; };
const DARK = "#141413";
function paint(node, color) {
  const l = lum(color), black = (l + .05) / (lum(DARK) + .05) >= 1.05 / (l + .05);
  const deep = l < .12; // a black button would vanish on it
  for (const [k, v] of Object.entries({ "--c": color, "--o": black ? DARK : "#FFFFFF", "--obtn": deep || !black && l < .2 ? "#FFFFFF" : DARK, "--obtx": deep || !black && l < .2 ? DARK : "#FFFFFF" })) node.style.setProperty(k, v);
}

// ---- words ----
const speed = v => v >= 9.95 ? String(Math.round(v)) : v.toFixed(1);
const secs = v => v >= 9.95 ? String(Math.round(v)) : v.toFixed(1);
const ms = v => v < 1000 ? `${v} ms` : `${secs(v / 1000)} s`;
function when(iso) {
  const d = new Date(iso), n = new Date(), day = x => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const days = Math.round((day(n) - day(d)) / 864e5), time = d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
  return days === 0 ? `today ${time}` : days === 1 ? `yesterday ${time}` : d.toLocaleDateString("en-GB", { day: "numeric", month: "long" });
}
const fives = s => 5 * Math.max(1, Math.round(s / 5)); // seconds nobody has to count
const left = s => s > 90 ? `${Math.ceil(s / 60)} minutes left` : s > 55 ? "1 minute left" : s > 3 ? `${fives(s)} seconds left` : "nearly done";
const lineName = { wifi: "this Wi-Fi", cable: "this cable", mobile: "this phone" };

// ---- home ----
function home() {
  const n = S.network, kind = S.line || n?.kind, f = $("field"), none = !S.configs.length;
  paint(document.body, n?.color ?? "#888888");
  const again = S.phase === "off" && S.want; // it did not work and will be tried again
  const ending = S.phase === "on" && !S.want;
  const state = none && S.phase === "off" ? "empty" : again ? "again" : ending ? "ending" : S.phase;
  f.className = "field" + ({ on: " on", connecting: " try", ending: " try", noline: " down", local: " down" }[state] ?? "");
  use("kind", kind || "wifi");
  const dead = S.phase === "noline" || S.phase === "local"; // whose line it is cannot be found out then
  text("place", !S.line && dead ? "" : n?.place || (n && !n.known && !none ? "First time here" : { wifi: "Wi-Fi", cable: "Cable", mobile: "Phone" }[kind] ?? ""));
  const name = !S.line && dead ? "No network" : n?.name ?? (dead ? "New network" : "…");
  big("name", name);
  const line = lineName[kind] ?? "this line";
  const [ic, words, label, mic, cmd] = {
    on: ["ok", !S.rest ? "Connected" : usesTunnel() ? "Connected for what you chose" : "Connected, but nothing uses it", "Disconnect", "pow", "disconnect"],
    connecting: ["dots", n?.known ? "Connecting" : "Trying your configs", "Stop", "off", "disconnect"],
    ending: ["dots", "Disconnecting", "Connect", "pow", "connect"],
    noline: ["warn", S.line ? `No internet on ${line}` : "This computer is offline", "Try again", "again", "connect"],
    local: ["warn", "Only sites inside Iran answer", ...(S.find ? ["Stop", "off", "disconnect"] : S.fronts ? ["Deep scan", "find", "deep"] : ["Try again", "again", "connect"])],
    empty: ["dots", "No configs yet", "Add configs", "plus", "add"],
    again: ["warn", "Not connected yet", "Stop trying", "off", "disconnect"],
    off: ["off", "Not connected", "Connect", "pow", "connect"],
  }[state];
  tiles(); route(S.phase === "on");
  use("sticon", ic); text("status", words); text("mainlabel", label); use("mainicon", mic); $("main").dataset.do = cmd;

  const open = S.find?.open, opening = open && !S.find.rows.length, look = S.find && (S.phase !== "connecting" || opening); // a deep scan begins with a look for open addresses
  $("look").hidden = !look;
  if (look) {
    text("looktext", opening ? `Looking for open addresses: ${open.tried} tried, ${open.found} open` : `${S.phase === "on" ? "Looking for a faster one" : "Testing your configs"}, ${left(S.find.left)}`);
    $("prog").classList.toggle("deep", !!open);
    [opening ? open.part : 1, ...S.find.parts].forEach((x, i) => $("prog").children[i].style.setProperty("--w", `${Math.round(x * 100)}%`));
  }
  const w = S.now, has = w && (w.down > 0 || w.open > 0);
  fact("down", has ? speed(w.down) : "", "Mbit/s"); fact("up", has && w.up > 0 ? speed(w.up) : "", "Mbit/s"); fact("open", has ? secs(w.open) : "", "s");
  const passed = S.find?.rows.filter(r => !["waiting", "trying", "silent"].includes(r.state)).length;
  text("cfg", w?.name ?? (S.phase === "connecting" && S.find && !opening ? `${passed} of ${S.find.rows.length} passed so far` : none ? "" : `${S.configs.length} configs`));
  $("toconfigs").parentNode.hidden = none; $("facts").hidden = none; $("tophone").hidden = !w;

  const waits = S.want && !S.find && (S.phase === "noline" || S.phase === "local");
  const stuck = S.phase === "on" && S.tunnels.find(t => t.state === "waiting");
  const note = S.note
    ?? (stuck ? { kind: "warn", text: `${stuck.name} ${stuck.configs.length ? "finds no way through here." : "has no configs left."}`, ...(stuck.configs.length ? { label: "Use the main tunnel", do: "borrow" } : { label: "Choose configs", do: "tunnel" }), key: stuck.way, fixed: true } : null)
    ?? (S.phase === "on" && S.mode === "vpn" && S.covers === "browsers" ? { kind: "warn", text: "Only browsers and similar apps are covered.", label: "Cover everything", do: "vpn", fixed: true } : null)
    ?? (S.phase === "on" && S.leak?.state === "leak" && !S.other ? { kind: "warn", text: `${/^as\d/.test(S.network?.key) ? S.network.name : "Your operator"} sees which sites you open.`, label: "Connect again", do: "retry", fixed: true } : null)
    ?? (S.phase === "on" && S.covers === "whole" && S.other ? { kind: "warn", text: `${S.other} is on as well. Turn it off, or the two get in each other’s way.`, fixed: true } : null)
    ?? (waits ? { kind: "", text: "Connects by itself when the line is back.", label: "Don’t", do: "disconnect", fixed: true } : null);
  $("note").hidden = !note; $("foot").hidden = !!note || none;
  $("todoor").hidden = !(S.phase === "on" && S.covers === "proxy"); text("address", doorUrl());
  if (note) {
    $("note").className = `note ${note.kind}`;
    text("notetext", note.text);
    $("noteact").hidden = !note.do || note.do === "scan" && cmd === "deep"; text("noteact", note.label ?? ""); $("noteact").dataset.do = note.do ?? ""; $("noteact").dataset.key = note.key ?? "";
    $("noteoff").hidden = !!note.fixed;
  }
  clearTimeout(noteTimer);
  if (S.note?.kind === "good") noteTimer = setTimeout(() => act("dismiss"), 15000);
  const part = S.configs.filter(c => c.chosen).length, long = S.find?.rows.length > few; // a long list is worth cutting down on the way
  $("fewer").hidden = !long; $("checked").hidden = long;
  const share = part < S.configs.length ? `${part} of ${S.configs.length}` : "";
  text("checked", S.checked ? `Checked ${when(S.checked)}${share && `, ${share}`}` : share && `${share} configs chosen`);
  $("toupdate").hidden = !S.update; text("toupdate", { loading: `${part100(S.update ?? {})}%`, installing: "Installing…" }[S.update?.state] ?? "Update");
  text("find", S.find ? "Stop looking" : S.checked ? "Find again" : "Find the best");
  $("find").hidden = S.phase !== "on" && S.phase !== "off";
  fit();
}
// Where the line is, and where the connection comes out. Between them stands who hears the names it asks for.
const [lands, shortLands] = ["long", "short"].map(style => new Intl.DisplayNames(["en"], { type: "region", style }));
const land = (code, how = lands) => { try { return lands.of(code) === code ? "" : how.of(code); } catch { return ""; } }; // Cloudflare has codes of its own for those it cannot place
const leaks = { asking: ["dots", "Checking DNS"], none: ["ok", "No DNS leak"], leak: ["warn", "DNS leak"], chosen: ["eye", "DNS skips the tunnel"], aside: ["eye", "DNS goes past Rah"], unknown: ["dots", "DNS not checked"] };
const leakSaid = () => { const [ic, words] = leaks[S.leak.state]; return [ic, S.leak.state === "none" && S.covers === "browsers" ? `${words} in browsers` : words]; };
function route(on) {
  const l = on ? S.leak : null;
  const end = (id, p) => {
    const name = land(p?.country), f = $(`${id}flag`);
    text(`${id}ip`, p?.ip ?? ""); text(`${id}land`, name); $(`${id}end`).disabled = !p;
    f.classList.toggle("none", !name); f.style.backgroundImage = name ? `url(flags/${p.country.toLowerCase()}.svg)` : "";
  };
  $("route").hidden = !S.here;
  $("hereend").classList.toggle("now", !on); $("thereend").classList.toggle("now", on); // the one that sites see at the moment has the arrow to the page about it
  end("here", S.here); end("there", on ? S.there : null);
  $("leak").hidden = $("dots2").hidden = !l;
  if (l) { const [ic, words] = leakSaid(); use("leakicon", ic); text("leaktext", words); $("leak").classList.toggle("bad", l.state === "leak"); }
}
$("leak").onclick = () => toDns();
$("hereend").onclick = $("thereend").onclick = () => go("sees");
// A search, extra tunnels, a note and a long name all want room. The two ends take what is left: both, only the one that counts now, or
// none. A single tunnel's field gives way before that.
function fit() {
  const home = $("home"), f = $("field"), at = $("tiles").querySelector(".ip");
  if (at) at.hidden = false;
  for (const [end, low] of [["", 0], ["", 1], ["small", 0], ["small", 1], ["away", 0], ["away", 1]]) {
    $("route").className = `route ${end}`; $("tiles").classList.toggle("low", !!low);
    if (home.scrollHeight <= home.clientHeight && f.scrollHeight <= f.clientHeight) break;
  }
  if (at) at.hidden = [...at.parentNode.children].some(e => e.scrollWidth > e.clientWidth); // the country and the names' mark come first
}
function fact(id, value, unit) {
  const want = value ? `${value} ${unit}` : "–";
  if ($(id).dataset.v === want) return;
  $(id).dataset.v = want;
  $(id).replaceChildren(...(value ? [`${value} `, el("small", "", unit)] : ["–"]));
}
$("main").onclick = e => { const d = e.currentTarget.dataset.do; d === "add" ? go("add") : d === "deep" ? act("scan", { on: true }) : act(d); };
$("find").onclick = () => S.find ? act("stopfind") : toChoose();
$("fewer").onclick = () => toChoose();
$("noteoff").onclick = () => act("dismiss");
$("noteact").onclick = e => { const { do: d, key } = e.currentTarget.dataset; d === "add" ? go("add") : d === "tunnel" ? toTunnel(S.tunnels.find(t => t.way === key)) : d === "vpn" ? act("mode", { text: "vpn" }) : d === "door" ? toDoor() : act(d, { key }); };
$("toconfigs").onclick = () => { bySub = false; seek(""); tab = shown = ""; go("configs"); };
$("tophone").onclick = () => phone(S.now.config, S.now.name);

// ---- groups: the same configs, sorted by where they came from, where they lead or what they are ----
const ways = { sub: "By subscription", land: "By country", kind: "By type", none: "In one list" }, few = 12;
let way = null, bySub = false, folds = new Map(), tab = "", tabbed = "", shown = "", sure = ""; // the tab picked, how the tabs look, which was last moved into view, the subscription "Remove" asks about
try { way = localStorage.getItem("way"); } catch { }
function sorted() { // what suits the list as long as nobody has picked. A single subscription is worth a tab, but not a tick
  if (bySub && page === "configs") return "sub"; // the way there was "Subscriptions" in the settings
  if (ways[way]) return way;
  if (page !== "configs" ? new Set(S.configs.map(c => c.sub ?? "")).size > 1 : S.subs.length) return "sub";
  return S.configs.length <= few ? "none" : S.configs.filter(c => c.land).length * 2 > S.configs.length ? "land" : "kind";
}
function groups(list = S.configs) {
  const w = sorted(), all = new Map(w === "sub" ? [["", "Added by hand"], ...S.subs.map(s => [s.key, s.name])].map(([k, name]) => [k, { name, list: [] }]) : []);
  for (const c of list) {
    const k = c[w] ?? "";
    if (!all.has(k)) all.set(k, { name: k || "No country named", list: [] });
    all.get(k).list.push(c);
  }
  const out = [...all].map(([k, g]) => ({ key: `${w} ${k}`, sub: w === "sub" ? k : "", ...g })).filter(g => g.list.length || g.sub && page === "configs");
  return w === "sub" ? out : out.sort((a, b) => a.key.endsWith(" ") - b.key.endsWith(" ") || a.name.localeCompare(b.name));
}
for (const s of document.querySelectorAll(".by select")) {
  s.append(...Object.entries(ways).map(([k, words]) => { const o = el("option", "", words); o.value = k; return o; }));
  s.onchange = () => { way = s.value; bySub = false; tab = ""; unfold(false); try { localStorage.setItem("way", way); } catch { } draw(); };
}
const showWay = () => { for (const s of document.querySelectorAll(".by select")) s.value = sorted(); };
const isOpen = (key, open) => folds.get(key) ?? open;
// Folds a group up or down. The head of a long one stays in sight.
function fold(box, key, open) {
  folds.set(key, !open); draw();
  const set = [...box.children].find(e => e.dataset.key === key);
  if (set && set.offsetTop - box.offsetTop < box.scrollTop) box.scrollTop = set.offsetTop - box.offsetTop;
}
function section(key, ...rows) { const s = el("section", "set", ...rows); s.dataset.key = key; return s; }
const online = () => !!S.line && S.phase !== "noline" && S.phase !== "local";
const keys = list => list.map(c => c.key);
const answers = c => c.ping > 0 || !c.ping && c.down > 0; // the last that was heard of it
function tally(list) { // for the head of a group that is folded up
  const is = (...states) => c => states.includes(c.state);
  const n = list.filter(c => answers(c) || is("passed", "racing", "done")(c)).length, busy = list.some(c => c.pinging || is("waiting", "trying")(c));
  return el("span", "v", busy || n || list.some(c => c.ping) ? `${n} answered${busy ? "…" : ""}` : "");
}

// ---- looking for a config ----
// By its name, country, type or subscription, in every tab. Each word has to be somewhere. Letters count without their marks, and the
// Arabic forms of ی and ک as the Persian ones, because keyboards give either.
let query = "", before = ""; // the tab that was open before
const flat = t => [...t].map(ch => ({ "ي": "ی", "ى": "ی", "ك": "ک" })[ch] ?? (/[٠-٩۰-۹]/.test(ch) ? String(ch.codePointAt(0) & 15) : [...ch.normalize("NFD")][0].toLowerCase()));
const wanted = () => flat(query).join("").split(/\s+/).filter(Boolean);
function seek(t) {
  if (!query && t) { before = tab; tab = "all"; } else if (query && !t) tab = before;
  query = t; $("cfindoff").hidden = !t; if ($("cfind").value !== t) $("cfind").value = t;
}
function hits() {
  const words = wanted(), subs = new Map(S.subs.map(s => [s.key, s.name]));
  return words.length ? S.configs.filter(c => { const all = flat([c.name, c.land, c.kind, subs.get(c.sub)].join(" ")).join(""); return words.every(w => all.includes(w)); }) : S.configs;
}
function named(name) { // with what was looked for underlined
  const words = wanted(), s = el("span", "n"); if (!words.length) { s.append(name); return s; }
  const ch = [...name], low = flat(name), on = ch.map(() => false);
  for (const w of words.map(w => [...w])) for (let i = 0; i + w.length <= low.length; i++) if (w.every((x, k) => low[i + k] === x)) on.fill(true, i, i + w.length);
  for (let i = 0, k; i < ch.length; i = k) { for (k = i; k < ch.length && on[k] === on[i]; k++); const t = ch.slice(i, k).join(""); s.append(on[i] ? el("mark", "", t) : t); }
  return s;
}
$("cfind").oninput = e => { seek(e.target.value); $("list").scrollTop = 0; draw(); };
$("cfindoff").onclick = () => { seek(""); $("cfind").focus(); draw(); };

// ---- configs ----
function configs() {
  const box = $("list"), all = S.configs, canPing = !S.find && online();
  if (!all.length && !S.subs.length) return go("home"); // the last one was removed
  const states = { waiting: "Waiting", trying: "Trying", passed: "Gets through", racing: "Racing", silent: "No answer", done: "Too slow" };
  const line = c => {
    const b = button("cf" + (c.current ? " cur" : ""), "", () => { opened = opened === c.key ? "" : c.key; draw(); }), out = [b];
    b.setAttribute("aria-expanded", opened === c.key);
    b.append(named(c.name));
    const ping = c.pinging ? "…" : c.ping > 0 ? ms(c.ping) : c.ping ? "–" : "", said = c.state === "silent" && c.ping > 0 ? "Answers again" : states[c.state];
    if (c.down > 0) b.append(el("span", "", speed(c.down)), el("span", "", c.up > 0 ? speed(c.up) : "–"), el("span", "", `${secs(c.open)} s`), el("span", "ping", ping));
    else if (said) b.append(el("span", "m", said), el("span", "ping", ping));
    else { b.classList.add("bare"); b.append(el("span", ping && ping !== "–" ? "" : "m", ping === "–" ? "No answer" : ping || "Not tested here")); }
    if (opened === c.key && c.setup) out.push(el("p", "how", c.setup));
    if (opened === c.key) {
      const qr = button("sbtn sq", "", () => phone(c.key, c.name)); qr.title = qr.ariaLabel = "Send to phone"; qr.append(icon("qr"));
      out.push(el("div", "acts",
        c.pinned ? button("sbtn", "Use the best one", () => act("best")) : button("sbtn", "Always use here", () => { act("use", { key: c.key }); go("home"); }),
        ...(canPing ? [button("sbtn", "Ping", () => act("ping", { keys: [c.key] }))] : []), qr, button("sbtn", "Remove", () => { opened = ""; act("remove", { key: c.key }); })));
    }
    return out;
  };
  const rows = (list, key) => {
    const silent = list.filter(c => c.state === "silent" && !(c.ping > 0)), out = list.filter(c => !silent.includes(c)).flatMap(line);
    if (!silent.length) return out;
    const open = isOpen(key, !!query), m = button("more", `${silent.length} gave no answer`, () => { folds.set(key, !open); draw(); });
    m.setAttribute("aria-expanded", open); m.append(icon("chev")); out.push(m);
    const dead = silent.filter(c => !c.other); // the rest works on another network
    if (open) { out.push(...silent.flatMap(line)); if (!S.find && dead.length) out.push(el("div", "acts", button("sbtn", dead.length === silent.length ? `Remove these ${dead.length}` : `Remove the ${dead.length} that work nowhere`, () => { folds.set(key, false); act("remove", { keys: keys(dead) }); }))); }
    return out;
  };
  const [list, open] = tabs(), n = open.list.length, sub = !query && S.subs.find(s => s.key === open.sub), acts = [];
  $("cfind").placeholder = `Search ${all.length} config${all.length === 1 ? "" : "s"}`;
  drawTabs(list, open);
  if (list.length > 1 && open !== list[0] || sub || query && n) {
    if (n > 1) { const b = button("sbtn", `Find the best of these${query ? ` ${n}` : ""}`, () => act("find", { keys: keys(open.list) })); b.disabled = !!S.find || !online(); acts.push(b); } // it stays, so that "Remove" does not change its place
    if (sub) acts.push(button("sbtn" + (sure === sub.key ? " er sure" : ""), sure !== sub.key ? "Remove" : n === 1 ? "Remove 1 config?" : n ? `Remove ${n} configs?` : "Remove it?", e => removeSub(open, list, e)));
  }
  keep(box, () => box.replaceChildren(...(acts.length ? [el("div", "acts", ...acts)] : []), ...(n ? rows(open.list, `${query ? `found ${wanted().join(" ")}` : "silent"} ${open.key}`) : [el("p", "how", query ? `Nothing found for “${query.trim()}”` : sub?.links ? "No configs of its own" : "Not loaded yet")])));
  const busy = all.some(c => c.pinging);
  $("configs").classList.toggle("pinged", busy || all.some(c => c.ping));
  $("ping").hidden = !canPing || !n; text("ping", busy ? "Stop ping" : "Ping"); $("ping").dataset.do = busy ? "endping" : "ping";
  $("cols").hidden = !all.length; showWay();
  $("cols").className = `cols ${!box.querySelector(".cf") ? "alone" : !box.querySelector(".cf:not(.bare)") ? "pings" : ""}`;
  const pinned = S.configs.find(c => c.pinned), r = el("div", "row", el("span", "", pinned ? `Always ${pinned.name}` : "Best on this network"));
  r.append(el("span", "v", S.find ? (S.phase === "connecting" ? "" : button("sbtn", "Stop looking", () => act("stopfind"))) : pinned ? button("sbtn", "Use the best one", () => act("best")) : button("sbtn", S.checked ? "Find again" : "Find the best", toChoose)));
  keep($("pick"), () => $("pick").replaceChildren(r)); $("pick").hidden = !all.length;
}
// The groups as tabs, after one with all configs. Until one is picked, the tab with the config in use is open.
function tabs() {
  const found = hits(), some = groups().length > 1, sets = groups(found).filter(g => !query || g.list.length), all = { key: "all", name: "All", list: found }, list = sets.length > 1 || query && some ? [all, ...sets] : sets[0]?.sub ? sets : [];
  return [list, list.find(t => t.key === tab) ?? (query ? all : null) ?? list.find(t => t !== all && t.list.some(c => c.current)) ?? list[0] ?? all];
}
function drawTabs(list, open) {
  const box = $("tabs"), here = t => t.key !== "all" && t.list.some(c => c.current), dead = t => t.list.length > 0 && t.list.every(c => !answers(c) && (c.state === "silent" || c.ping));
  const looks = JSON.stringify([open.key, ...list.map(t => [t.key, t.name, t.list.length, here(t), dead(t)])]), place = JSON.stringify([open.key, ...list.map(t => t.key)]);
  $("tabbar").hidden = !list.length;
  $("list").role = list.length ? "tabpanel" : null; $("list").ariaLabel = list.length ? open.name : null;
  if (tabbed !== looks) { // else they stay as they are, so that no click falls between two drawings
    const x = box.scrollLeft, held = box.contains(document.activeElement);
    tabbed = looks;
    box.replaceChildren(...list.map(t => {
      const b = button("sbtn tab" + (dead(t) ? " dead" : ""), "", () => pick(t.key));
      b.role = "tab"; b.ariaSelected = String(t === open); b.tabIndex = t === open ? 0 : -1; b.title = t.name; b.dataset.key = t.key;
      b.append(...(here(t) ? [el("span", "here")] : []), el("span", "n", t.name), el("span", "q", t.list.length || ""));
      return b;
    }));
    box.scrollLeft = x;
    if (held) box.querySelector("[aria-selected=true]")?.focus({ preventScroll: true });
  }
  edges();
  if (list.length && shown !== place) {
    const b = box.querySelector("[aria-selected=true]");
    box.scrollTo({ left: b.offsetLeft - (box.clientWidth - b.offsetWidth) / 2, behavior: shown && !matchMedia("(prefers-reduced-motion: reduce)").matches ? "smooth" : "auto" });
    shown = place; edges();
  }
}
function edges() { // the row fades where it goes on, and what does not fit is behind the arrow
  const box = $("tabs"), bar = $("tabbar"), open = bar.classList.contains("open");
  $("alltabs").hidden = !open && box.scrollWidth <= bar.clientWidth + 20;
  box.classList.toggle("l", !open && box.scrollLeft > 1); box.classList.toggle("r", !open && box.scrollLeft < box.scrollWidth - box.clientWidth - 1);
}
function unfold(open) { $("tabbar").classList.toggle("open", open); $("alltabs").setAttribute("aria-expanded", open); if (!open) shown = ""; }
function pick(key) { tab = key; if ($("tabbar").classList.contains("open")) unfold(false); $("list").scrollTop = 0; draw(); }
// The address of a subscription is gone with it, so the button asks once more. Anything else takes the question back.
function removeSub(t, list, e) {
  if (sure !== t.sub) { sure = t.sub; return draw(); }
  if (e.detail > 1) return; // the second half of a double click
  const i = list.indexOf(t);
  sure = ""; pick((list[i + 1] ?? list[i - 1])?.key ?? ""); act("removesub", { key: t.sub });
  $("tabs").querySelector("[aria-selected=true]")?.focus({ preventScroll: true }); // not on the next tab's "Remove"
}
addEventListener("click", e => { if (sure && !e.target.closest?.(".sure")) { sure = ""; setTimeout(draw); } }, true);
$("tabs").onscroll = edges;
$("tabs").addEventListener("wheel", e => { if (!e.deltaX && !$("tabbar").classList.contains("open")) { e.preventDefault(); $("tabs").scrollLeft += e.deltaY; } }, { passive: false });
$("tabs").onkeydown = e => {
  const all = [...$("tabs").children], i = all.indexOf(document.activeElement), to = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: all.length - 1 }[e.key];
  if (to === undefined || i < 0) return;
  const b = all[(to + all.length) % all.length];
  e.preventDefault(); b.focus({ preventScroll: true }); pick(b.dataset.key);
};
$("alltabs").onclick = () => { unfold(!$("tabbar").classList.contains("open")); draw(); };
// Redrawing must not lose the scroll position or the keyboard's place.
function keep(box, draw) {
  const y = box.scrollTop, all = () => [...box.querySelectorAll("button, input")], i = all().indexOf(document.activeElement);
  draw();
  box.scrollTop = y;
  if (i >= 0) all()[Math.min(i, all().length - 1)]?.focus({ preventScroll: true });
}
$("toadd").onclick = () => go("add");
$("ping").onclick = e => { const [, open] = tabs(); act(e.currentTarget.dataset.do, open.key === "all" && !query ? {} : { keys: keys(open.list) }); };

// ---- ticking configs: what a search looks at, and what an extra tunnel uses ----
let ticks = new Set();
const how = () => document.querySelector("#how :checked").value; // find, or scan for a deep one
for (const i of $("how").querySelectorAll("input")) i.onchange = () => draw();
function toChoose() {
  if (S.configs.length < 2) return act("find");
  $("how").querySelector("input").checked = true; // the usual way, unless somebody wants the other one now
  ticks = new Set(keys(S.configs.filter(c => c.chosen)));
  go("choose");
}
function tickRows(box) {
  const sets = groups();
  const tick = (list, cls) => {
    const n = list.filter(c => ticks.has(c.key)).length, l = el("label", cls), i = el("input", "tick");
    i.type = "checkbox"; i.checked = n === list.length; i.indeterminate = n > 0 && !i.checked;
    i.onchange = () => { for (const c of list) i.checked ? ticks.add(c.key) : ticks.delete(c.key); draw(); };
    l.append(i); return [l, n];
  };
  const line = c => {
    const [l] = tick([c], "cf");
    l.append(el("span", "n", c.name), el("span", "q", [c.down > 0 && `${speed(c.down)} Mbit/s`, c.ping > 0 && ms(c.ping)].filter(Boolean).join(", ") || (c.state === "silent" || c.ping ? "No answer" : "")));
    return l;
  };
  const group = g => {
    const key = `tick ${g.key}`, open = isOpen(key, S.configs.length <= few), [l, n] = tick(g.list, "grp"), f = button("ib", "", () => fold(box, key, open));
    l.append(el("span", "n", g.name), el("span", "q", n && n < g.list.length ? `${n} of ${g.list.length}` : g.list.length), open ? "" : tally(g.list));
    f.setAttribute("aria-expanded", open); f.ariaLabel = g.name; f.append(icon("chev"));
    return section(key, el("div", "pair", l, f), ...(open ? [el("div", "in", ...g.list.map(line))] : []));
  };
  keep(box, () => box.replaceChildren(...(sets.length > 1 ? sets.map(group) : S.configs.map(line))));
  showWay();
}
function choose() {
  const on = S.configs.filter(c => ticks.has(c.key));
  tickRows($("ticks"));
  const take = which => () => { ticks = new Set(keys(S.configs.filter(which))); draw(); };
  keep($("quick"), () => $("quick").replaceChildren(button("sbtn", "All", take(() => true)), ...(S.configs.some(answers) ? [button("sbtn", "Answered", take(answers))] : []), button("sbtn", "None", take(() => false))));
  const deep = how() === "scan", takes = S.takes[0] + S.takes[1] * on.length + (deep ? 25 : 0), cur = S.configs.find(c => c.current);
  $("how").hidden = !S.fronts;
  const time = takes > 90 ? `${Math.round(takes / 60)} minutes` : deep || takes > 55 ? "a minute" : `${fives(takes)} seconds`;
  text("takes", !online() ? "There is no internet at the moment." : !on.length ? "Tick at least one." : `Takes ${deep ? "up to" : "about"} ${time}.${cur && !on.includes(cur) ? ` ${cur.name} runs along, to compare.` : ""}`);
  $("dofind").disabled = !on.length || !online();
  text("dofind", deep ? on.length > 1 ? `Deep scan of ${on.length}` : "Deep scan" : on.length === 1 ? "Test this one" : on.length ? `Find the best of ${on.length}` : "Find the best");
}
$("dofind").onclick = () => { act(how(), { keys: keys(S.configs.filter(c => ticks.has(c.key))) }); goBack(); };

// ---- adding ----
let checkTimer = 0;
$("links").oninput = () => { clearTimeout(checkTimer); checkTimer = setTimeout(check, 150); };
async function check() {
  const r = await call("/api/do", { do: "check", text: $("links").value }), rows = [];
  const row = (...what) => rows.push(told(...what));
  if (r.count) row("ok", "ok", r.count === 1 ? "1 config ready" : `${r.count} configs ready`);
  if (r.subs) row("ok", "ok", r.subs === 1 ? "1 subscription" : `${r.subs} subscriptions`);
  if (r.known) row("", "dots", `${r.known} already here`);
  for (const b of r.bad ?? []) row("er", "warn", `${b.name}: ${b.reason}`);
  if (!rows.length && $("links").value.trim()) row("er", "warn", "There is no config link in this text.");
  $("found").replaceChildren(...rows); $("found").hidden = !rows.length;
  $("doadd").disabled = !(r.count || r.subs) || adding;
  text("doadd", adding ? "Adding…" : r.count > 1 ? `Add ${r.count} configs` : r.count ? "Add 1 config" : r.subs ? "Add the subscription" : "Add");
}
$("doadd").onclick = async () => {
  adding = true; $("doadd").disabled = true; text("doadd", "Adding…");
  const r = await act("add", { text: $("links").value });
  adding = false;
  if (r.error) { $("found").replaceChildren(told("er", "warn", r.error)); $("found").hidden = false; $("doadd").disabled = false; text("doadd", "Try again"); return; }
  $("links").value = ""; check(); await refresh(); go("home", true);
};

// ---- phone ----
let phoneLink = "";
async function phone(key, name) {
  const r = await call("/api/do", { do: "phone", key });
  if (r.error) return;
  phoneLink = r.text;
  big("phonename", r.network ?? name); text("phonecfg", r.network ? name : "");
  qrcode.stringToBytes = qrcode.stringToBytesFuncs["UTF-8"];
  const q = qrcode(0, "L"); q.addData(phoneLink); q.make();
  $("qr").innerHTML = q.createSvgTag({ scalable: true, margin: 0 }); // drawn by the library from the link, no page text in it
  const set = [r.fragment && `Fragment on: ${r.fragment}.`, r.mux ? `Mux on: ${r.mux}.` : "Mux off."].filter(Boolean).join(" ");
  $("phonehint").hidden = !r.fragment && !r.mux;
  text("phonehint", `In the phone’s app: ${set}`);
  text("copylink", "Copy link");
  go("phone");
}
$("copylink").onclick = async () => { await call("/api/copy", { text: phoneLink }); text("copylink", "Copied"); setTimeout(() => text("copylink", "Copy link"), 2000); };

// ---- a newer version of the app ----
const part100 = u => u.size ? Math.floor(u.got / u.size * 100) : 0, mb = n => (n / 1e6).toFixed(n < 9.95e6 ? 1 : 0);
function update() {
  const u = S.update, went = u?.got > 0 && u.state === "out"; // a part is here
  text("uphead", u ? `Rah ${u.version}` : `Rah ${S.version}`); text("upfrom", u ? `You have ${S.version}. Your configs and settings stay.` : "This is the newest version.");
  if ($("upnotes").dataset.of !== (u?.notes ?? "")) { $("upnotes").dataset.of = u?.notes ?? ""; $("upnotes").replaceChildren(...markdown(u?.notes ?? "")); }
  $("upbar").hidden = !u || u.state === "out" && !went; $("upbar").firstChild.style.setProperty("--w", `${u ? u.state === "installing" ? 100 : part100(u) : 0}%`);
  const all = u?.size ? `${mb(u.size)} MB` : "", got = all && u.got ? `${mb(u.got)} of ${all}` : all;
  const words = !u ? "" : u.trouble || { loading: got, installing: "Rah closes and opens again." }[u.state] || `${got && `${got}. Then `}Rah closes and opens again. You are offline for about 10 seconds.`;
  text("upsaid", words); $("upsaid").classList.toggle("er", !!u?.trouble);
  $("upgo").hidden = !u; $("upgo").disabled = u?.state === "installing";
  text("upgo", !u ? "" : { loading: "Stop", installing: "Installing…" }[u.state] ?? (u.trouble ? "Try again" : went ? "Go on" : "Update"));
}
$("toupdate").onclick = () => go("update");
$("upweb").onclick = () => call("/api/releases", {});
$("upgo").onclick = () => act(S.update.state === "loading" ? "stopfetch" : "update");
// What the notes of a version are written with: points, bold words, code and links, of which only the words stay.
function markdown(t) {
  const words = s => s.split(/(\*\*.+?\*\*|`[^`]+`|\[[^\]]+\]\([^)]+\))/).map(x => x.startsWith("**") && x.length > 4 ? el("strong", "", ...words(x.slice(2, -2))) : x.startsWith("`") && x.length > 2 ? el("code", "", x.slice(1, -1)) : x.replace(/^\[([^\]]+)\]\([^)]+\)$/, "$1"));
  return t.split(/\n{2,}/).filter(b => b.trim()).map(b => /^[-*] /.test(b) ? el("ul", "", ...b.split(/\n(?=[-*] )/).map(p => el("li", "", ...words(p.slice(2))))) : el("p", "", ...words(b.replace(/^#+ /, ""))));
}

// ---- the mode, and the proxy that programs are told to use ----
const modes = [["vpn", "VPN", "Every app"], ["system", "System Proxy", "Browsers"], ["proxy", "Proxy", "Apps you set up"]];
const doorUrl = () => `${S.door.http ? "http" : "socks5"}://${S.door.ip}:${S.door.port}`;
let mine = null; // its settings with the password, which the state leaves out
async function copyDoor(b) {
  try { await navigator.clipboard.writeText(doorUrl()); } catch { // the web view may not allow it
    const t = el("textarea"); t.value = doorUrl(); document.body.append(t); t.select(); document.execCommand("copy"); t.remove();
  }
  b.textContent = "Copied"; setTimeout(() => { b.textContent = "Copy"; }, 1500);
}
$("copy").onclick = e => copyDoor(e.currentTarget);
async function toDoor() { mine = (await call("/api/do", { do: "door" })).door; text("doorsaid", ""); go("door"); }
let turn = Promise.resolve(), pressed = false; // one change after the other: each builds on what the one before it left
const setDoor = change => turn = turn.catch(() => { }).then(() => sendDoor(change));
addEventListener("pointerdown", () => { pressed = true; }, true);
for (const e of ["pointerup", "pointercancel"]) addEventListener(e, () => { pressed = false; if (page === "door") setTimeout(draw); }, true);
async function sendDoor(change) {
  const next = { ...mine, ...change }, r = await act("setdoor", { door: next });
  text("doorsaid", r.error ?? ""); if (!r.error) mine = next;
  await refresh(); draw(); return !r.error;
}
// A made-up password at once: a switch that is on while the proxy is still open would be a lie.
const newPass = () => [...crypto.getRandomValues(new Uint8Array(12))].map(n => "abcdefghjkmnpqrstuvwxyz23456789"[n % 31]).join("");
const lock = on => setDoor(on ? { user: "rah", pass: newPass() } : { user: "", pass: "" });
function door() {
  const box = $("doorset"); if (!mine) return;
  const v = JSON.stringify([mine, S.door]), typing = [...box.querySelectorAll(".short, .mid")].some(i => i === document.activeElement && i.value !== i.defaultValue);
  if (box.dataset.v === v || pressed || typing) return; // what is being clicked or typed stays in place
  box.dataset.v = v;
  const field = (cls, words, value, run) => {
    const l = el("label", "row"), i = el("input", cls); i.defaultValue = value; i.spellcheck = false; i.autocomplete = "off"; l.style.color = "inherit"; l.append(el("span", "", words), i);
    i.onkeydown = e => { if (e.key === "Enter") i.blur(); };
    i.onchange = async () => { if (!await run(i.value.trim())) i.value = value; }; return [l, i];
  };
  const kinds = el("div", "seg"); kinds.setAttribute("role", "radiogroup"); kinds.ariaLabel = "Type";
  kinds.append(...[[false, "SOCKS5"], [true, "HTTP"]].map(([http, name]) => { const l = el("label", "", name), r = el("input"); r.type = "radio"; r.name = "kind"; r.checked = !!mine.http === http; r.onchange = () => setDoor({ http }); l.append(r); return l; }));
  const copy = button("sbtn copy", "Copy", () => copyDoor(copy)), rows = [el("div", "row", el("span", "", "Type"), kinds)];
  const [port, number] = field("short", "Port", mine.port, p => setDoor({ port: Number(p) || 0 })); number.inputMode = "numeric"; number.maxLength = 5;
  rows.push(port, toggle("Other devices can use it", !!mine.share, share => setDoor({ share })), toggle("Ask for a password", !!mine.user, lock));
  if (mine.user) {
    const [user] = field("mid", "Username", mine.user, user => setDoor({ user })), [pass, secret] = field("mid", "Password", mine.pass, pass => setDoor({ pass }));
    secret.type = "password"; secret.onfocus = () => { secret.type = "text"; }; secret.onblur = () => { secret.type = "password"; }; rows.push(user, pass);
  }
  const open = el("div", "note warn", el("span", "", "Every device on this network can use it."), button("sbtn", "Set a password", () => lock(true)));
  const at = document.activeElement?.closest("#doorset") ? [...box.querySelectorAll("input,button")].indexOf(document.activeElement) : -1;
  box.replaceChildren(el("div", "blk", el("div", "row", el("span", "addr", doorUrl()), copy)), ...(mine.share && !mine.user ? [open] : []), el("div", "blk", ...rows));
  if (at >= 0) box.querySelectorAll("input,button")[at]?.focus(); // the keyboard stays where it was
}

// ---- settings ----
let looked = ""; // what came of looking for a newer version just now
function settings() {
  const block = (title, ...rows) => el("section", "", el("h3", "", title), el("div", "blk", ...rows));
  const link = (words, value, run) => { const b = button("row", "", run), v = el("span", "v", el("span", "", value)); v.append(icon("chev")); b.append(el("span", "", words), v); return b; };
  const out = [block("Mode", ...modes.map(([k, name, covers]) => {
    const l = el("label", "row radio"), r = el("input", "pick"); r.type = "radio"; r.name = "mode"; r.checked = S.mode === k; r.onchange = () => act("mode", { text: k });
    l.append(r, el("span", "", name), el("span", "v", covers)); return l;
  }), ...(S.mode === "proxy" ? [link(`${S.door.http ? "HTTP" : "SOCKS5"} ${S.door.ip}:${S.door.port}`, S.door.locked ? "Password" : "", toDoor)] : [])), block("Connection",
    toggle("Iranian sites skip the tunnel", S.iran, on => act("iran", { on })),
    link("Apps and sites", [many(S.tunnels.length, "tunnel"), many(S.rules.length, "rule")].filter(Boolean).join(", ") || "No rules", () => go("rules")),
    ...(S.tunnels.length ? [toggle("If a tunnel fails, use the main one", S.lend, on => act("lend", { on }))] : []),
    ...(S.subs.length ? [link("Subscriptions", S.subs.length, () => { bySub = true; seek(""); tab = shown = ""; go("configs"); })] : []),
    ...(S.mode === "vpn" ? [link("DNS", dnsName(S.dns), toDns)] : []),
    link("What sites see", "", () => go("sees")),
    toggle("Move to a better config by itself", S.move, on => act("move", { on })),
    toggle("Open when the computer starts", S.login, on => call("/api/login", { on }).then(refresh)))];
  if (S.networks.length) out.push(block("Networks", ...S.networks.map(n => {
    const b = button("row", "", () => { netKey = n.key; $("nname").value = n.name; $("nplace").value = n.place; swatches(n.color); go("net"); }), s = el("span", "sw");
    s.style.setProperty("--c", n.color); b.append(s, el("span", "", n.place ? `${n.name}, ${n.place}` : n.name));
    const v = el("span", "v", n.here ? "Here now" : n.best ?? ""); v.append(icon("chev")); b.append(v); return b;
  })));
  const now = el("div", "row", el("span", "", `Rah ${S.version}`)), check = button("sbtn", "Check now", async () => {
    looked = "Asking…"; draw();
    const r = await act("look"); looked = r.error ?? "Up to date"; await refresh(); draw();
  });
  check.disabled = looked === "Asking…"; now.append(el("span", "v", looked, check));
  out.push(block("Updates", toggle("Look for new versions", S.look, on => act("updates", { on })), S.update ? link(`Rah ${S.update.version}`, { out: "Get it", loading: `${part100(S.update)}%`, installing: "Installing…" }[S.update.state], () => go("update")) : now));
  keep($("sets"), () => $("sets").replaceChildren(...out));
}
// ---- apps, sites and addresses with a way of their own, in groups by that way ----
const colours = { tunnel2: "#4C5FD5", tunnel3: "#B4457A", tunnel4: "#1F7A74", tunnel5: "#8A5A1E" }; // white text reads on each
const many = (n, what) => n ? `${n} ${what}${n > 1 ? "s" : ""}` : "";
let ruleOpen = "", path = "", found = [], marked = new Map(), placeTimer = 0;
const isTunnel = way => way.startsWith("tunnel"), usesTunnel = () => S.rules.some(r => isTunnel(r.way));
const ruleKey = r => `${r.kind} ${r.name.toLowerCase()}`;
const goals = () => [["tunnel", "Main tunnel", "Main tunnel"], ...S.tunnels.map(t => [t.way, t.name, t.name]), ["direct", "Skips the tunnel", "Skip the tunnel"], ["block", "Blocked", "Block"]].map(([way, name, verb]) => ({ way, name, verb }));
const goal = way => goals().find(g => g.way === way);
function rules() {
  const said = S.mode === "proxy" ? "Only programs that use the proxy are covered now. All others skip the tunnel, whatever you choose here."
    : S.mode === "system" ? "Only browsers and similar apps are covered now. Other apps skip the tunnel, whatever you choose here."
    : S.rest && !usesTunnel() ? "Nothing uses the tunnel now. Add the apps and sites that should." : "";
  text("rulesaid", said); $("rulesaid").hidden = !said;
  const box = $("rulelist"), all = goals();
  const line = r => {
    const key = ruleKey(r), open = ruleOpen === key, b = button("cf bare", "", () => { ruleOpen = open ? "" : key; draw(); }), give = way => { ruleOpen = ""; act("rules", { rules: [r], way }); };
    b.setAttribute("aria-expanded", open); b.append(el("span", "n", r.title));
    return open ? [b, el("div", "acts", ...all.filter(g => g.way !== r.way).map(g => button("sbtn", g.verb, () => give(g.way))), button("sbtn", "Remove", () => give("")))] : [b];
  };
  keep(box, () => box.replaceChildren(...all.map(g => {
    const list = S.rules.filter(r => r.way === g.way), t = S.tunnels.find(t => t.way === g.way), key = `goes ${g.way}`;
    const open = isOpen(key, t ? !list.length || S.rules.length <= few : list.length > 0 && S.rules.length <= few), h = button("grp", "", () => fold(box, key, open));
    if (t) { const d = el("span", "dot"); d.style.setProperty("--c", colours[t.way]); h.append(d); }
    const rest = g.way === (S.rest ? "direct" : "tunnel"), name = t && S.configs.find(c => c.key === t.configs[0])?.name;
    h.append(el("span", "n", g.name), el("span", "v", t ? t.config ?? (t.configs.length > 1 ? `Best of ${t.configs.length}` : name ?? "No configs left") : rest ? "Everything else" : list.length || ""), icon("chev"));
    h.setAttribute("aria-expanded", open);
    if (!open) return section(key, h);
    return section(key, h, ...(t ? [el("div", "acts", button("sbtn", "Change configs", () => toTunnel(t)))] : []), ...list.flatMap(line),
      el("div", "acts adds", button("sbtn", "Add apps", () => toApps(g.way)), button("sbtn", "Add sites", () => { path = g.way; go("sites"); })));
  })));
  $("newtunnel").hidden = S.tunnels.length >= Object.keys(colours).length || !S.configs.length;
  keep($("rest"), () => $("rest").replaceChildren(toggle("Everything else skips the tunnel", S.rest, on => act("rest", { on }))));
}
const headline = (id, what) => { const g = goal(path); if (!g) return go("rules"); text(id, `${what}: ${g.name}`); };
async function toApps(way) {
  path = way; marked = new Map(); $("appfind").value = ""; $("appsaid").hidden = true; go("apps");
  found = (await call("/api/do", { do: "apps" })).apps ?? []; draw();
}
function apps() {
  headline("apphead", "Add apps");
  const typed = $("appfind").value.trim(), low = typed.toLowerCase(), names = a => [a.title, a.name].map(n => n.toLowerCase()), box = $("applist");
  const line = (a, words = a.title) => {
    const key = ruleKey(a), l = el("label", "cf"), i = el("input", "tick"), has = S.rules.find(r => ruleKey(r) === key);
    i.type = "checkbox"; i.checked = marked.has(key); i.onchange = () => { i.checked ? marked.set(key, a) : marked.delete(key); draw(); };
    l.append(i, el("span", "n", words), el("span", "q", has ? goal(has.way)?.name ?? "" : "")); return l;
  };
  const rows = found.filter(a => names(a).some(n => n.includes(low))).map(a => line(a));
  if (typed && !found.some(a => names(a).includes(low))) rows.push(line({ kind: "app", name: typed, title: "" }, `A program named “${typed}”`));
  keep(box, () => box.replaceChildren(...rows));
  $("doapps").disabled = !marked.size; text("doapps", marked.size > 1 ? `Add ${marked.size} apps` : "Add");
}
$("appfind").oninput = () => draw();
$("doapps").onclick = async () => {
  const r = await act("rules", { rules: [...marked.values()], way: path });
  if (!r.error) return goBack();
  text("appsaid", r.error); $("appsaid").hidden = false;
};
const sites = () => headline("sitehead", "Add sites");
$("places").oninput = () => { clearTimeout(placeTimer); placeTimer = setTimeout(checkPlaces, 150); };
async function checkPlaces() {
  const r = await call("/api/do", { do: "places", text: $("places").value }), rows = [];
  if (r.count) rows.push(told("ok", "ok", `${r.count} ready`));
  if (r.known) rows.push(told("", "dots", r.known === 1 ? "1 has a rule already, which changes" : `${r.known} have a rule already, which changes`));
  for (const b of r.bad ?? []) rows.push(told("er", "warn", `${b.name}: ${b.reason}`));
  $("placed").replaceChildren(...rows); $("placed").hidden = !rows.length;
  $("dosites").disabled = !r.count; text("dosites", r.count > 1 ? `Add ${r.count}` : "Add");
}
$("dosites").onclick = async () => {
  const r = await act("rules", { text: $("places").value, way: path });
  if (r.error) return $("placed").replaceChildren(told("er", "warn", r.error));
  $("places").value = ""; goBack();
};

// ---- extra tunnels ----
let tunWay = ""; // the one the page is about, empty for a new one
const asks = () => sure === "tunnel" && !!tunWay;
function toTunnel(t) {
  tunWay = t?.way ?? ""; sure = ""; ticks = new Set(t?.configs ?? []);
  $("tunname").value = t?.name ?? ""; $("tunsaid").hidden = true; go("tunnel");
}
$("newtunnel").onclick = () => toTunnel();
function tunnel() {
  const t = S.tunnels.find(t => t.way === tunWay), on = S.configs.filter(c => ticks.has(c.key)), n = S.rules.filter(r => r.way === tunWay).length;
  text("tunhead", t ? t.name : "New tunnel");
  tickRows($("tunticks"));
  $("dotunnel").disabled = !on.length; text("dotunnel", on.length > 1 ? `Use the best of ${on.length}` : on.length ? `Use ${on[0].name}` : "Choose its configs");
  $("untunnel").hidden = !t; text("untunnel", !asks() ? "Remove this tunnel" : n ? `Remove it? The main tunnel takes its ${many(n, "rule")}.` : "Remove it?"); $("untunnel").classList.toggle("sure", asks());
}
$("dotunnel").onclick = async () => {
  const r = await act("tunnel", { key: tunWay, name: $("tunname").value, keys: keys(S.configs.filter(c => ticks.has(c.key))) });
  if (r.error) { text("tunsaid", r.error); $("tunsaid").hidden = false; return; }
  await refresh(); goBack();
};
$("untunnel").onclick = async e => {
  if (!asks()) { sure = "tunnel"; return draw(); }
  if (e.detail > 1) return; // the second half of a double click
  sure = ""; await act("untunnel", { key: tunWay }); await refresh(); goBack();
};
// Each has a field of its own under the big one on the first page.
function tiles() {
  const box = $("tiles"), list = S.tunnels, n = list.length;
  box.hidden = !n || !S.configs.length; box.className = `tiles${n > 1 ? " two" : ""}${n > 2 ? " rows" : ""}`;
  if (box.children.length !== n) box.replaceChildren(...list.map(() => { const b = el("button"); b.append(el("span", "t"), el("span", "u")); return b; }));
  list.forEach((t, i) => {
    const b = box.children[i], [cls, ic, words] = { on: ["on", "ok", t.config ?? "Connected"], trying: ["try", "dots", "Connecting"], waiting: ["down", "warn", "No way through"], main: ["try", "ok", "Uses the main tunnel"], off: ["", "off", "Not connected"] }[t.state];
    const from = t.state === "on" && t.there ? land(t.there.country, shortLands) : "", dns = t.state === "on" && leaks[t.leak], bad = t.leak === "leak"; // its country takes the place of the config's name once it is known
    b.className = `field ${cls}`; b.style.setProperty("--c", colours[t.way]); b.style.setProperty("--o", "#fff");
    b.onclick = () => { folds.set(`goes ${t.way}`, true); go("rules"); };
    const looks = JSON.stringify([ic, t.name, words, from, t.there?.ip, t.leak, n]); if (b.dataset.v === looks) return;
    b.dataset.v = looks; b.firstChild.textContent = t.name; b.title = t.config ?? "";
    const sign = icon(ic); let first = [sign, el("span", "", words)];
    if (from) { const f = el("span", "flag"); f.style.backgroundImage = `url(flags/${t.there.country.toLowerCase()}.svg)`; first = [f, el("span", bad && n > 1 ? "unseen" : "", from), ...(n === 1 ? [el("span", "ip", t.there.ip)] : [])]; }
    if (dns) { const m = el("span", `dns${bad ? " bad" : ""}`); m.append(icon(dns[0]), el("span", "", n === 1 || bad ? dns[1] : "DNS")); m.title = dns[1]; first.push(m); }
    b.lastChild.replaceChildren(...first);
  });
}

// ---- what sites see ----
// Some sites say it themselves, those "see". For the others it is worked out from the way their traffic takes: they "should see".
let seeOpen = "";
const routeName = way => way === "tunnel" ? "the main tunnel" : S.tunnels.find(t => t.way === way)?.name ?? "a tunnel";
function sight(x) { // the words on the right, those below, and more when it is open
  const where = x.own ? "your own address" : x.ip || `the address of ${routeName(x.way)}`, whose = x.owner ? `, ${x.owner}` : "", inside = !!x.way && x.way !== "direct";
  const [right, below] = {
    asking: ["…", "Asking"], said: [land(x.country), `Sees ${where}${whose}`], should: [land(x.country), `Should see ${where}${whose}`],
    led: ["Not known", `Your DNS server leads it to ${x.owner}`], blocked: ["Nothing", "It gets nothing from you"], house: inside ? ["Not known", `It is in the network behind ${routeName(x.way)}`] : ["At home", "It is in your own network"], noname: ["No answer", "No address was found for it"],
  }[x.state] ?? ["", "Not checked yet"];
  const more = [];
  if (x.state === "said" || x.state === "should") {
    if (x.own && x.ip) more.push(`Your own address is ${x.ip}.`);
    more.push(!x.way ? "Rah is not connected." : inside ? `Goes through ${routeName(x.way)}.` : { iran: "It is reached inside Iran, so it skips the tunnel.", rule: "Skips the tunnel by your rule.", rest: "Skips the tunnel, like everything without a rule." }[x.why] ?? "Skips the tunnel.");
    if (x.other) more.push(inside ? `That is not where ${routeName(x.way)} comes out: your server or your DNS server sends it another way.` : "That is not your own address: your DNS server or your operator sends it another way.");
    more.push(x.state === "said" ? "The site says so itself." : "The site does not say what it sees.");
  } else if (x.state === "led") more.push(`It answers with an address that is not the site’s own. Whoever is there takes your traffic along, so Rah cannot tell what the site sees.${x.way && S.mode === "vpn" && S.dns && x.why !== "rule" ? " DNS on Automatic ends that." : ""}`);
  else if (x.state === "blocked") more.push(x.why === "filter" ? "The filter on this line stops it." : x.way === "block" ? "Blocked by your rule." : `${routeName(x.way)} finds no way through.`);
  if (x.named) more.push(`A program that leaves the name to the proxy, as with socks5h://, ${x.named === "direct" ? "skips the tunnel" : x.named === "block" ? "gets nothing through" : `goes through ${routeName(x.named)}`}.`);
  return [right, below, more.join(" ")];
}
function sees() {
  const list = S.sites ?? [], asking = list.filter(x => x.state === "asking").length, done = list.filter(x => x.state && x.state !== "asking"), old = done.some(x => x.old), own = done.filter(x => x.own).length;
  const known = done.filter(x => ["said", "should", "blocked"].includes(x.state)).length, unsure = done.filter(x => x.state === "led" || x.state === "house" && x.way && x.way !== "direct").length;
  const line = x => {
    const [right, below, more] = sight(x), open = seeOpen === x.site, f = el("span", "flag"), name = x.ip && land(x.country);
    f.classList.toggle("none", !name); if (name) f.style.backgroundImage = `url(flags/${x.country.toLowerCase()}.svg)`;
    const b = button("see" + (x.own && x.way && x.way !== "direct" ? " own" : ""), "", () => { seeOpen = open ? "" : x.site; draw(); });
    b.setAttribute("aria-expanded", open); b.append(f, el("span", "n", x.name), el("span", "", right), el("span", "w", below));
    return open ? [b, ...(more ? [el("p", "how", more)] : []), el("div", "acts", button("sbtn", "Remove", () => { seeOpen = ""; act("removesite", { key: x.site }); }))] : [b];
  };
  // Pages can read these two, whatever way they are reached. A clock that does not fit the country gives the person away.
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone, at = (S.phase === "on" ? S.there : S.here)?.country;
  let odd = false; try { const l = new Intl.Locale("und", { region: at }), zones = l.getTimeZones?.() ?? l.timeZones; odd = !!zones?.length && !zones.includes(zone); } catch { }
  const tongues = [...new Set([...navigator.languages, ...S.tongues ?? []].map(l => new Intl.DisplayNames(["en"], { type: "language" }).of(l.split("-")[0])))].join(", ");
  const facts = [el("h3", "", "Browsers also tell them"), el("div", "row", el("span", "", "Your clock"), el("span", `v${odd ? " odd" : ""}`, `${zone.split("/").at(-1).replaceAll("_", " ")}${odd ? `, not ${land(at)}` : ""}`)), el("div", "row", el("span", "", "Your languages"), el("span", "v", tongues))];
  $("seelist").classList.toggle("old", old);
  keep($("seelist"), () => $("seelist").replaceChildren(...list.flatMap(line), ...facts));
  const connecting = S.phase === "connecting"; // what is seen then is about to change
  const whom = S.phase !== "on" ? "" : { browsers: "From browsers, ", proxy: "Through the proxy, " }[S.covers] ?? "";
  text("seesaid", !online() ? "There is no internet at the moment." : connecting ? "Rah is connecting." : asking ? `${done.length} of ${list.length} checked` : old ? "Your connection has changed since." : !done.length ? "" : [
    known && `${whom}${own || (whom ? "none" : "None")} of ${known} see${own > 1 ? "" : "s"} your own address.`, unsure && `${unsure} ${unsure > 1 ? "are" : "is"} not known.`,
    S.phase === "on" && S.rules.some(r => r.kind === "app") && "Apps with a rule of their own can differ.",
  ].filter(Boolean).join(" "));
  $("dosee").disabled = !!asking || !list.length || !online() || connecting; text("dosee", asking ? "Checking…" : done.length ? "Check again" : list.length ? `Check ${list.length} site${list.length === 1 ? "" : "s"}` : "Check");
}
$("dosee").onclick = () => act("see");
$("seeadd").oninput = e => { $("seego").hidden = !e.target.value.trim(); $("seebad").hidden = true; };
$("seeform").onsubmit = async e => {
  e.preventDefault(); const typed = $("seeadd").value.trim(); if (!typed) return;
  const r = await act("addsites", { text: typed }), [bad] = r.bad ?? [];
  if (bad) { text("seebad", `${bad.name}: ${bad.reason}`); $("seebad").hidden = false; }
  if (r.count || !bad) { $("seeadd").value = ""; $("seego").hidden = true; $("seelist").scrollTop = 0; }
};

// ---- DNS ----
const servers = [["", "Automatic"], ["system", "This computer’s own"], ["1.1.1.1", "Cloudflare"], ["8.8.8.8", "Google"], ["9.9.9.9", "Quad9"], ["own", "My own"]];
const ownText = d => servers.some(([k]) => k === d) ? "" : d;
const dnsName = d => servers.find(([k]) => k === d)?.[1] ?? d;
let dnsPick = "";
function toDns() { dnsPick = ownText(S.dns) ? "own" : S.dns; $("dnsown").value = ownText(S.dns); said(""); go("dns"); }
// The computer's own can be changed in the system's settings while this page is open.
const lookAtNames = () => { if (page === "dns" && !document.hidden) call("/api/do", { do: "ownnames" }).then(refresh).catch(() => { }); };
setInterval(lookAtNames, 2000); addEventListener("focus", lookAtNames);
function said(words, bad) { text("dnssaid", words); $("dnssaid").className = "said" + (bad ? " er" : ""); }
function dns() {
  keep($("dnslist"), () => $("dnslist").replaceChildren(...servers.map(([k, name]) => {
    const l = el("label", "row"), r = el("input", "pick"); r.type = "radio"; r.name = "dns"; r.checked = dnsPick === k;
    r.onchange = () => { dnsPick = k; said(""); dns(); if (k === "own") $("dnsown").focus(); };
    l.append(el("span", "", name));
    const sub = k === "system" ? S.ownDns?.[0] : /^\d/.test(k) ? k : "";
    if (sub) l.append(el("span", "v", sub));
    l.append(r); return l;
  })));
  $("dnsown").hidden = dnsPick !== "own" || S.mode !== "vpn";
  $("dnslist").hidden = $("dnssave").hidden = S.mode !== "vpn"; // in the other modes the programs that are covered leave names to Rah
  $("asked").hidden = !S.leak; if (!S.leak) return;
  const [ic, words] = leakSaid(), r = told(S.leak.state === "leak" ? "er" : "", ic, words), asking = S.leak.state === "asking", again = button("sbtn", "Check again", () => { if (!asking) act("outside", { on: true }); });
  again.ariaDisabled = String(asking); r.append(el("span", "v", again));
  const by = S.leak.by?.length ? el("div", "row", el("span", "", S.leak.state === "none" ? "Answered by" : "Asked at"), el("span", "v", S.leak.by.join(", "))) : null;
  keep($("asked"), () => $("asked").replaceChildren(r, ...(by ? [by] : [])));
}
$("dnssave").onclick = async () => {
  const b = $("dnssave"); b.disabled = true; text("dnssave", "Checking…"); said("");
  const r = await call("/api/do", { do: "dns", text: dnsPick === "own" ? $("dnsown").value.trim() || "?" : dnsPick });
  b.disabled = false; text("dnssave", "Save");
  if (r.error) return said(r.error, true);
  if (!r.text) { refresh(); return goBack(); }
  said(`Saved. ${r.text}`); refresh();
};

const palette = ["#F47B20", "#FFCB05", "#0095DA", "#993366", "#A3C426", "#2AA7A1", "#D64550", "#5B8DEF", "#8C7AE6", "#6C8EAD"];
function swatches(cur) {
  const all = palette.some(c => c.toLowerCase() === cur.toLowerCase()) ? palette : [cur, ...palette];
  $("colors").replaceChildren(...all.map((c, i) => { const r = el("input"); r.type = "radio"; r.name = "color"; r.value = c; r.checked = c.toLowerCase() === cur.toLowerCase(); r.ariaLabel = `Colour ${i + 1}`; r.style.setProperty("--c", c); return r; }));
}
$("nsave").onclick = async () => { await act("network", { key: netKey, name: $("nname").value, place: $("nplace").value, color: document.querySelector("#colors input:checked")?.value }); goBack(); };
$("nforget").onclick = async () => { await act("forget", { key: netKey }); goBack(); };

// ---- moving between pages ----
function go(to, clean) {
  if (clean) back = []; else if (to !== page) back.push(page);
  if (to === "home") back = [];
  page = to;
  for (const m of document.querySelectorAll("main")) m.hidden = m.id !== to;
  $("back").hidden = to === "home"; $("gear").hidden = to !== "home"; if (to !== "home") $("toupdate").hidden = true;
  if (to === "settings") looked = "";
  document.body.classList.toggle("sub-open", to !== "home");
  if (to === "add") { check(); $("links").focus(); }
  if (to === "dns") lookAtNames(); if (to === "sees") { seeOpen = ""; $("seebad").hidden = true; }
  if (to === "rules") ruleOpen = ""; if (to === "tunnel" && !tunWay) $("tunname").focus(); if (to === "apps") $("appfind").focus(); if (to === "sites") { checkPlaces(); $("places").focus(); }
  draw();
}
function goBack() { const to = back.pop() ?? "home"; page = ""; go(to); back.pop(); }
$("back").onclick = goBack;
$("gear").onclick = () => go("settings");
addEventListener("keydown", e => {
  if (sure && e.repeat) e.preventDefault(); // a key held down asks, but does not answer
  if (page === "configs" && (e.code === "KeyF" && (e.metaKey || e.ctrlKey) || e.key.length === 1 && e.key !== " " && !e.metaKey && !e.ctrlKey && !e.altKey && !/^(INPUT|SELECT)$/.test(document.activeElement?.tagName))) { $("cfind").focus(); if (e.metaKey || e.ctrlKey) e.preventDefault(); return; }
  if (e.key !== "Escape") return;
  if (page === "configs" && query) { seek(""); draw(); } else if (sure) { sure = ""; draw(); } else if (page !== "home") goBack();
});
$("min").onclick = () => call("/api/window", { text: "min" });
$("close").onclick = () => call("/api/window", { text: "close" });

function draw() { if (S) ({ home, configs, choose, settings, door, dns, update, rules, apps, sites, tunnel, sees }[page] ?? (() => { }))(); }
let last = "", busy = false;
async function refresh() {
  if (busy || document.hidden && S) return;
  busy = true;
  try {
    const s = await call("/api/state"), j = JSON.stringify(s);
    if (j !== last) { last = j; S = s; document.documentElement.classList.toggle("windows", s.windows); draw(); }
    if (s.toUpdate && page !== "update") go("update"); // from the menu by the clock
  } catch { } finally { busy = false; }
}
setInterval(refresh, 500);
document.addEventListener("visibilitychange", refresh);
const lookOutside = () => { if (!document.hidden) call("/api/do", { do: "outside" }).catch(() => { }); }; // it only asks for what is no longer fresh
setInterval(lookOutside, 60000); for (const w of ["focus", "visibilitychange"]) addEventListener(w, lookOutside);
refresh();
// The web view hands the first button the keyboard when the window opens. The outline waits until keys are used.
addEventListener("keydown", () => document.documentElement.classList.add("keys"), true);
addEventListener("pointerdown", () => document.documentElement.classList.remove("keys"), true);
}
