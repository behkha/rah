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

let S = null, page = "home", back = [], opened = "", silentOpen = false, netKey = "", adding = false, noteTimer = 0;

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
function when(iso) {
  const d = new Date(iso), n = new Date(), day = x => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const days = Math.round((day(n) - day(d)) / 864e5), time = d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
  return days === 0 ? `today ${time}` : days === 1 ? `yesterday ${time}` : d.toLocaleDateString("en-GB", { day: "numeric", month: "long" });
}
const left = s => s > 90 ? `${Math.ceil(s / 60)} minutes left` : s > 45 ? "1 minute left" : "nearly done";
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
    on: ["ok", "Connected", "Disconnect", "pow", "disconnect"],
    connecting: ["dots", n?.known ? "Connecting" : "Trying your configs", "Stop", "off", "disconnect"],
    ending: ["dots", "Disconnecting", "Connect", "pow", "connect"],
    noline: ["warn", S.line ? `No internet on ${line}` : "This computer is offline", "Try again", "again", "connect"],
    local: ["warn", "Only sites inside Iran answer", "Try again", "again", "connect"],
    empty: ["dots", "No configs yet", "Add configs", "plus", "add"],
    again: ["warn", "Not connected yet", "Stop trying", "off", "disconnect"],
    off: ["off", "Not connected", "Connect", "pow", "connect"],
  }[state];
  use("sticon", ic); text("status", words); text("mainlabel", label); use("mainicon", mic); $("main").dataset.do = cmd;

  const look = S.find && S.phase !== "connecting";
  $("look").hidden = !look;
  if (look) {
    text("looktext", `${S.phase === "on" ? "Looking for a faster one" : "Testing your configs"}, ${left(S.find.left)}`);
    [...$("prog").children].forEach((x, i) => x.style.setProperty("--w", `${Math.round(S.find.parts[i] * 100)}%`));
  }
  const w = S.now, has = w && (w.down > 0 || w.open > 0);
  fact("down", has ? speed(w.down) : "", "Mbit/s"); fact("up", has ? speed(w.up) : "", "Mbit/s"); fact("open", has ? secs(w.open) : "", "s");
  const passed = S.find?.rows.filter(r => !["waiting", "trying", "silent"].includes(r.state)).length;
  text("cfg", w?.name ?? (S.phase === "connecting" && S.find ? `${passed} of ${S.find.rows.length} passed so far` : none ? "" : `${S.configs.length} configs`));
  $("toconfigs").parentNode.hidden = none; $("facts").hidden = none; $("tophone").hidden = !w;

  const waits = S.want && (S.phase === "noline" || S.phase === "local");
  const note = S.note
    ?? (S.phase === "on" && S.whole && S.covers === "browsers" ? { kind: "warn", text: "Only browsers and similar apps are covered.", label: "Cover everything", do: "whole", fixed: true } : null)
    ?? (S.phase === "on" && S.covers === "whole" && S.other ? { kind: "warn", text: `${S.other} is on as well. Turn it off, or the two get in each other’s way.`, fixed: true } : null)
    ?? (waits ? { kind: "", text: "Connects by itself when the line is back.", label: "Don’t", do: "disconnect", fixed: true } : null);
  $("note").hidden = !note; $("foot").hidden = !!note || none;
  if (note) {
    $("note").className = `note ${note.kind}`;
    text("notetext", note.text);
    $("noteact").hidden = !note.do; text("noteact", note.label ?? ""); $("noteact").dataset.do = note.do ?? "";
    $("noteoff").hidden = !!note.fixed;
  }
  clearTimeout(noteTimer);
  if (S.note?.kind === "good") noteTimer = setTimeout(() => act("dismiss"), 15000);
  text("checked", S.checked ? `Checked ${when(S.checked)}` : "");
  text("find", S.find ? "Stop looking" : S.checked ? "Find again" : "Find the best");
  $("find").hidden = S.phase !== "on" && S.phase !== "off";
}
function fact(id, value, unit) {
  const want = value ? `${value} ${unit}` : "–";
  if ($(id).dataset.v === want) return;
  $(id).dataset.v = want;
  $(id).replaceChildren(...(value ? [`${value} `, el("small", "", unit)] : ["–"]));
}
$("main").onclick = e => e.currentTarget.dataset.do === "add" ? go("add") : act(e.currentTarget.dataset.do);
$("find").onclick = () => act(S.find ? "stopfind" : "find");
$("noteoff").onclick = () => act("dismiss");
$("noteact").onclick = e => { const d = e.currentTarget.dataset.do; d === "add" ? go("add") : d === "whole" ? act("whole", { on: true }) : act(d); };
$("toconfigs").onclick = () => go("configs");
$("tophone").onclick = () => phone(S.now.config, S.now.name);

// ---- configs ----
function configs() {
  const rows = [], silent = S.configs.filter(c => c.state === "silent"), live = S.configs.filter(c => c.state !== "silent");
  const line = c => {
    const b = button("cf" + (c.current ? " cur" : ""), "", () => { opened = opened === c.key ? "" : c.key; draw(); });
    b.setAttribute("aria-expanded", opened === c.key);
    b.append(el("span", "n", c.name));
    if (c.down > 0) b.append(el("span", "", speed(c.down)), el("span", "", c.up > 0 ? speed(c.up) : "–"), el("span", "", `${secs(c.open)} s`));
    else b.append(el("span", "m", { waiting: "Waiting", trying: "Trying", passed: "Gets through", racing: "Racing", silent: "No answer", done: "Too slow" }[c.state] ?? "Not tested here"));
    rows.push(b);
    if (opened === c.key && c.setup) rows.push(el("p", "how", c.setup));
    if (opened === c.key) rows.push(el("div", "acts",
      c.pinned ? button("sbtn", "Use the best one", () => act("best")) : button("sbtn", "Always use here", () => { act("use", { key: c.key }); go("home"); }),
      button("sbtn", "Send to phone", () => phone(c.key, c.name)), button("sbtn", "Remove", () => { opened = ""; act("remove", { key: c.key }); })));
  };
  live.forEach(line);
  if (silent.length) {
    const m = button("more", `${silent.length} gave no answer`, () => { silentOpen = !silentOpen; draw(); });
    m.setAttribute("aria-expanded", silentOpen); m.append(icon("chev")); rows.push(m);
    const dead = silent.filter(c => !c.other).length; // the rest works on another network
    if (silentOpen) { silent.forEach(line); if (!S.find && dead) rows.push(el("div", "acts", button("sbtn", dead === silent.length ? `Remove these ${dead}` : `Remove the ${dead} that work nowhere`, () => { silentOpen = false; act("removesilent"); }))); }
  }
  keep($("list"), () => $("list").replaceChildren(...rows));
  $("cols").hidden = !live.length;
  const pinned = S.configs.find(c => c.pinned), r = el("div", "row", el("span", "", pinned ? `Always ${pinned.name}` : "Best on this network"));
  r.append(el("span", "v", S.find ? (S.phase === "connecting" ? "" : button("sbtn", "Stop looking", () => act("stopfind"))) : pinned ? button("sbtn", "Use the best one", () => act("best")) : button("sbtn", "Find again", () => act("find"))));
  keep($("pick"), () => $("pick").replaceChildren(r));
}
// Redrawing must not lose the scroll position or the keyboard's place.
function keep(box, draw) {
  const y = box.scrollTop, all = () => [...box.querySelectorAll("button, input")], i = all().indexOf(document.activeElement);
  draw();
  box.scrollTop = y;
  if (i >= 0) all()[Math.min(i, all().length - 1)]?.focus({ preventScroll: true });
}
$("toadd").onclick = () => go("add");

// ---- adding ----
let checkTimer = 0;
$("links").oninput = () => { clearTimeout(checkTimer); checkTimer = setTimeout(check, 150); };
async function check() {
  const r = await call("/api/do", { do: "check", text: $("links").value }), rows = [];
  const row = (cls, ic, words) => { const e = el("div", "row"); const s = el("span", cls); s.append(icon(ic)); e.append(s, el("span", "", words)); rows.push(e); };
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
  if (r.error) { const e = el("div", "row"), s = el("span", "er"); s.append(icon("warn")); e.append(s, el("span", "", r.error)); $("found").replaceChildren(e); $("found").hidden = false; $("doadd").disabled = false; text("doadd", "Try again"); return; }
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
  text("copy", "Copy link");
  go("phone");
}
$("copy").onclick = async () => { await call("/api/copy", { text: phoneLink }); text("copy", "Copied"); setTimeout(() => text("copy", "Copy link"), 2000); };

// ---- settings ----
function settings() {
  const block = (title, ...rows) => el("section", "", el("h3", "", title), el("div", "blk", ...rows));
  const toggle = (words, on, run) => { const l = el("label", "row"), i = el("input", "tgl"); i.type = "checkbox"; i.checked = on; i.onchange = () => run(i.checked); l.style.color = "inherit"; l.append(el("span", "", words), i); return l; };
  const link = (words, value, run) => { const b = button("row", "", run), v = el("span", "v", el("span", "", value)); v.append(icon("chev")); b.append(el("span", "", words), v); return b; };
  const out = [block("Connection",
    toggle("Cover the whole computer", S.whole, on => act("whole", { on })),
    toggle("Iranian sites skip the tunnel", S.iran, on => act("iran", { on })),
    ...(S.whole ? [link("DNS", dnsName(S.dns), () => { dnsPick = ownText(S.dns) ? "own" : S.dns; $("dnsown").value = ownText(S.dns); said(""); go("dns"); })] : []),
    toggle("Move to a better config by itself", S.move, on => act("move", { on })),
    toggle("Open when the computer starts", S.login, on => call("/api/login", { on }).then(refresh)))];
  if (S.networks.length) out.push(block("Networks", ...S.networks.map(n => {
    const b = button("row", "", () => { netKey = n.key; $("nname").value = n.name; $("nplace").value = n.place; swatches(n.color); go("net"); }), s = el("span", "sw");
    s.style.setProperty("--c", n.color); b.append(s, el("span", "", n.place ? `${n.name}, ${n.place}` : n.name));
    const v = el("span", "v", n.here ? "Here now" : n.best ?? ""); v.append(icon("chev")); b.append(v); return b;
  })));
  if (S.subs.length) out.push(block("Subscriptions", ...S.subs.map(u => { let h = u; try { h = new URL(u).host; } catch { } const r = el("div", "row", el("span", "", h)); r.append(el("span", "v", button("sbtn", "Remove", () => act("removesub", { key: u })))); return r; })));
  out.push(el("span", "ver", `Rah ${S.version}`));
  keep($("sets"), () => $("sets").replaceChildren(...out));
}
// ---- DNS ----
const servers = [["", "Automatic"], ["system", "This computer’s own"], ["1.1.1.1", "Cloudflare"], ["8.8.8.8", "Google"], ["9.9.9.9", "Quad9"], ["own", "My own"]];
const ownText = d => servers.some(([k]) => k === d) ? "" : d;
const dnsName = d => servers.find(([k]) => k === d)?.[1] ?? d;
let dnsPick = "";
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
  $("dnsown").hidden = dnsPick !== "own";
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
  $("back").hidden = to === "home"; $("gear").hidden = to !== "home";
  document.body.classList.toggle("sub-open", to !== "home");
  if (to === "add") { check(); $("links").focus(); }
  draw();
}
function goBack() { const to = back.pop() ?? "home"; page = ""; go(to); back.pop(); }
$("back").onclick = goBack;
$("gear").onclick = () => go("settings");
addEventListener("keydown", e => { if (e.key === "Escape" && page !== "home") goBack(); });
$("min").onclick = () => call("/api/window", { text: "min" });
$("close").onclick = () => call("/api/window", { text: "close" });

function draw() { if (S) ({ home, configs, settings, dns }[page] ?? (() => { }))(); }
let last = "", busy = false;
async function refresh() {
  if (busy || document.hidden && S) return;
  busy = true;
  try {
    const s = await call("/api/state"), j = JSON.stringify(s);
    if (j !== last) { last = j; S = s; document.documentElement.classList.toggle("windows", s.windows); draw(); }
  } catch { } finally { busy = false; }
}
setInterval(refresh, 500);
document.addEventListener("visibilitychange", refresh);
refresh();
// The web view hands the first button the keyboard when the window opens. The outline waits until keys are used.
addEventListener("keydown", () => document.documentElement.classList.add("keys"), true);
addEventListener("pointerdown", () => document.documentElement.classList.remove("keys"), true);
}
