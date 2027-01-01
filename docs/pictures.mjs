// Takes the README's pictures of the real window, with example data: node docs/pictures.mjs (needs Google Chrome).
// Names are made up, addresses are from the ranges reserved for documentation.
import { execFileSync, spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { extname, join, resolve } from "node:path";

process.chdir(resolve(import.meta.dirname, ".."));
const at = new Date(); at.setHours(9, 41, 0, 0); if (at > new Date()) at.setDate(at.getDate() - 1);
const conf = (name, sub, down, up, open, ping, more) => ({ key: `${sub}/${name}`, name, sub, land: /(Germany|Netherlands|Finland|France|Turkey)/.exec(name)?.[1] ?? "", kind: "gRPC", state: down ? "ok" : ping < 0 ? "silent" : "new", down, up, open, ping, chosen: true, drops: false, current: false, pinned: false, ...more });
const called = { sina: c => `VIP ${c}`, backup: c => `${c}, spare`, work: c => `Office ${c}` };
const some = (sub, n) => Array.from({ length: n }, (_, i) => conf((called[sub] ?? (c => c))(`${["Netherlands", "Finland", "Germany", "France", "Turkey"][i % 5]} ${1 + Math.floor(i / 5)}`), sub, 0, 0, 0, i % 7 === 6 ? -1 : 90 + i * 7 % 110));
const base = {
  n: 1, version: "1", phase: "on", want: true, covers: "whole", line: "wifi", find: null, note: null, checked: at, pinned: false, whole: true, mode: "vpn", door: { http: false, ip: "127.0.0.1", port: 21080 }, iran: true, rules: [], rest: false, tunnels: [],
  lend: false, move: true, dns: "", ownDns: [], tongues: ["en", "fa"], networks: [], takes: [12, .1], update: null, look: true, windows: false, login: true,
  here: { ip: "203.0.113.24", country: "IR" }, there: { ip: "198.51.100.7", country: "DE" }, leak: { state: "none", by: ["Cloudflare"] }, sites: [],
};
const site = (name, state, more) => ({ site: name, name, state, ip: "198.51.100.7", country: "DE", owner: "Hetzner", way: "tunnel", ...more }), own = { ip: "203.0.113.24", country: "IR", owner: "Irancell", own: true, way: "direct" };
const irancell = { ...base, network: { key: "a", name: "Irancell", color: "#FFCB05", place: "Home", known: true, kind: "wifi" }, now: { config: "/frankfurt-ws", name: "frankfurt-ws", down: 86, up: 21, open: .4 }, subs: [{ key: "atlas", name: "Atlas", links: 52 }],
  configs: [conf("frankfurt-ws", "", 86, 21, .4, 58, { current: true }), conf("frankfurt-grpc", "", 71, 18, .5, 61), conf("helsinki-xhttp", "", 64, 24, .6, 72), conf("helsinki-reality", "", 38, 9.4, .9, 96), conf("old-server", "", 0, 0, 0, -1), ...some("atlas", 52)] };
const asiatech = { ...base, network: { key: "b", name: "Asiatech", color: "#F47B20", place: "Office", known: true, kind: "cable" }, now: { config: "aria/Germany 1", name: "Germany 1", down: 64, up: 22, open: .3 },
  subs: [["aria", "Aria Net", 8], ["friends", "Friends", 5], ["sina", "Sina VIP", 24], ["backup", "Backup list", 9], ["work", "Work servers", 5], ["old", "Old one", 3]].map(([key, name, links]) => ({ key, name, links })),
  configs: [conf("Germany 1", "aria", 64, 22, .3, 180, { current: true }), conf("Germany 2", "aria", 47, 18, .3, 126), conf("Netherlands 1", "aria", 41, 25, .4, 98), conf("Finland", "aria", 27, 12, .5, 123), ...some("aria", 4),
    conf("home", "", 0, 0, 0, 88), conf("spare", "", 0, 0, 0, 130), conf("test", "", 0, 0, 0, -1), ...some("friends", 5), ...some("sina", 24), ...some("backup", 9), ...some("work", 5), ...some("old", 3)] };
for (const c of asiatech.configs) c.chosen = ["aria", "work"].includes(c.sub);
const checked = { ...irancell, sites: [site("chatgpt.com", "said"), site("google.com", "should"), site("youtube.com", "should"), site("x.com", "said"), site("instagram.com", "should"), site("bank.ir", "should", { ...own, why: "iran" }), site("github.com", "should"), site("digikala.com", "should", { ...own, why: "iran" })] };
const click = q => `d.querySelector(${JSON.stringify(q)}).click();`;
const pictures = {
  "window.png": [[irancell, ""], [irancell, click("#toconfigs")]],
  "sites.png": [[checked, click("#thereend")], [checked, `${click("#thereend")} const l = d.querySelector("#seelist"); l.children[0].click(); l.scrollTop = 0; setTimeout(() => { l.scrollTop = 9999; }, 200);`]],
  "groups.png": [[asiatech, `${click("#toconfigs")} const i = d.querySelector("#cfind"); i.value = "ger"; i.dispatchEvent(new w.Event("input"));`], [asiatech, click("#find")]],
};
let now;
const page = () => `<!DOCTYPE html><meta charset="utf-8"><style>body{margin:0;background:#D7D8D0;width:890px;height:680px;position:relative;overflow:hidden}div{position:absolute;top:30px;width:400px;height:620px;border-radius:18px;overflow:hidden}iframe{width:400px;height:620px;border:0;color-scheme:dark}i{position:absolute;top:18px;width:13px;height:13px;border-radius:50%;z-index:1}</style>
${now.map((_, k) => `<div style="left:${30 + 430 * k}px"><i style="left:19px;background:#FF5F57"></i><i style="left:39px;background:#FEBC2E"></i><i style="left:59px;background:#28C840"></i><iframe src="/?${k}"></iframe></div>`).join("")}
<script>${now.map(([, does], k) => `{ const f = document.querySelectorAll("iframe")[${k}]; f.onload = () => { const w = f.contentWindow, d = f.contentDocument; d.documentElement.style.colorScheme = "dark"; setTimeout(() => { ${does} }, 900); }; }`).join("\n")}</script>`;
const server = createServer((q, r) => {
  const { pathname } = new URL(q.url, "http://x"), send = (type, body) => r.writeHead(200, { "Content-Type": type }).end(body);
  if (pathname === "/picture") return send("text/html", page());
  if (pathname === "/api/state") return send("application/json", JSON.stringify(now[q.headers.referer.endsWith("?1") ? 1 : 0][0]));
  if (pathname.startsWith("/api/")) return send("application/json", "{}");
  if (pathname === "/favicon.ico") return r.writeHead(404).end();
  send({ ".css": "text/css", ".js": "text/javascript", ".svg": "image/svg+xml" }[extname(pathname)] ?? "text/html", readFileSync(join("ui", pathname === "/" ? "index.html" : pathname)));
}).listen(8899, "127.0.0.1");
const profile = mkdtempSync(join(tmpdir(), "rah-pictures-"));
for (const [name, windows] of Object.entries(pictures)) {
  now = windows;
  await new Promise(done => spawn("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", ["--headless=new", `--user-data-dir=${profile}`, "--no-first-run", "--hide-scrollbars", "--force-prefers-reduced-motion", "--force-device-scale-factor=2", "--window-size=890,680", "--virtual-time-budget=6000", `--screenshot=${resolve("docs", name)}`, "http://127.0.0.1:8899/picture"], { stdio: "ignore" }).on("exit", done));
  console.log(name, execFileSync("sips", ["-g", "pixelWidth", "-g", "pixelHeight", join("docs", name)], { encoding: "utf8" }).match(/\d+$/gm).join(" x "));
}
server.close(); rmSync(profile, { recursive: true, force: true });
