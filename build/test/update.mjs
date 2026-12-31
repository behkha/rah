// Has Rah on a Mac update itself and looks what stands in its place afterwards.
//
//   node build/test/update.mjs          a minute, with little programs in place of the new versions, in a folder of its own
//   node build/test/update.mjs real     with dist/Rah.dmg and /Applications/Rah.app, which it overwrites: for GitHub's Mac, not for one in use
//
// The copy under test asks a pretend GitHub on this computer (github.mjs). The released program cannot be told to.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { networkInterfaces, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { flags, github } from "./github.mjs";

process.chdir(resolve(import.meta.dirname, "../.."));
const real = process.argv[2] === "real", sleep = ms => new Promise(r => setTimeout(r, ms)), run = (...a) => execFileSync(...a, { stdio: ["ignore", "pipe", "pipe"], encoding: "utf8" });
const tmp = realpathSync(mkdtempSync(join(tmpdir(), "rah-update-"))), ip = Object.entries(networkInterfaces()).filter(([n]) => n.startsWith("en")).flatMap(([, a]) => a).find(a => a.family === "IPv4" && !a.internal).address;
const sha = f => createHash("sha256").update(readFileSync(f)).digest("hex");
let failed = 0; const check = (name, ok, more = "") => { if (!ok) failed++; console.log(`${ok ? "PASS" : "FAIL"}  ${name}${more !== "" ? "  | " + more : ""}`); };

function app(at, exe, version = "1.0") {
  mkdirSync(join(at, "Contents/MacOS"), { recursive: true }); run("cp", [exe, join(at, "Contents/MacOS/Rah")]);
  writeFileSync(join(at, "Contents/Info.plist"), `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>app.rah.try</string><key>CFBundleExecutable</key><string>Rah</string><key>CFBundlePackageType</key><string>APPL</string><key>CFBundleShortVersionString</key><string>${version}</string><key>LSMinimumSystemVersion</key><string>13.0</string><key>LSUIElement</key><true/></dict></plist>`);
  run("codesign", ["--force", "--sign", "-", "--identifier", "app.rah.try", at]);
}
// Says that it runs. A good one does what engine/update_darwin.go does at its start, a bad one ends at once, and one that is dead does not even
// answer the question that has to be answered before it gets the place.
function dummy(kind) {
  const dir = join(tmp, kind); mkdirSync(dir);
  writeFileSync(join(dir, "main.go"), `package main
import ("fmt"; "os"; "path/filepath"; "time")
var _ = fmt.Println
func main() {
	if len(os.Args) > 1 && os.Args[1] == "operator" { ${kind === "dead" ? "os.Exit(3)" : `fmt.Println("Irancell")`}; return }
	self, _ := os.Executable()
	beside := filepath.Join(filepath.Dir(self), "../../..")
	os.WriteFile(filepath.Join(beside, "ran-${kind}"), nil, 0o600)
	${kind === "good" ? `old, _ := filepath.Glob(filepath.Join(beside, ".rah-before-*")); for _, d := range old { os.RemoveAll(d) }; time.Sleep(6 * time.Second)` : "_ = time.Now"}
}`);
  run("go", ["build", "-o", join(dir, "exe"), join(dir, "main.go")]);
  app(join(dir, "image/Rah.app"), join(dir, "exe"), "99.0.0");
  run("hdiutil", ["create", "-quiet", "-ov", "-volname", "Rah", "-fs", "HFS+", "-srcfolder", join(dir, "image"), join(dir, "Rah.dmg")]);
  return join(dir, "Rah.dmg");
}

async function once(kind, image, port, folder) {
  const site = await github(image, "99.0.0", ip, port + 100), at = join(folder, "Rah.app"), exe = join(at, "Contents/MacOS/Rah"), before = sha(exe), data = join(tmp, `data-${kind}`);
  const ask = async (path, body) => (await fetch(`http://127.0.0.1:${port}${path}`, body && { method: "POST", headers: { "X-Rah": "1" }, body: JSON.stringify(body) })).json();
  const p = spawn(exe, ["serve"], { env: { ...process.env, RAH_DATA: data, RAH_PORT: String(port) }, stdio: "ignore" }); let ended = 0; p.on("exit", () => { ended = Date.now(); });
  const until = async (f, secs) => { for (let i = 0; i < secs * 5; i++) { try { const s = await ask("/api/state"); if (f(s)) return s; } catch { } await sleep(200); } };
  let s = await until(s => s.here, 40); await ask("/api/do", { do: "look" }); s = await until(s => s.update?.size, 20);
  check(`${kind}: the newer version is offered with its size and what is new`, s?.update?.size === site.size && s.update.notes === "- **New:** all of it.", s?.update && `${s.update.version}, ${s.update.size} bytes`);
  const t0 = Date.now(); await ask("/api/do", { do: "update" });
  const left = () => readdirSync(folder).filter(n => n.startsWith(".rah-before-"));
  if (kind === "dead") {
    s = await until(s => s.update?.trouble, 60);
    check("dead: a version that does not run here does not get the place", sha(exe) === before && !ended && !left().length, s?.update?.trouble);
    const mine = () => run("hdiutil", ["info"]).split("================").find(x => x.includes(data))?.match(/\/dev\/disk\d+/)?.[0]; // the way by hand has opened it
    for (let i = 0; i < 30 && !mine(); i++) await sleep(500);
    check("dead: the disk image is open for the way by hand", !!mine()); spawnSync("hdiutil", ["detach", "-quiet", "-force", mine() ?? "none"]);
    p.kill();
  } else {
    for (let i = 0; i < 600 && !ended; i++) await sleep(100);
    const parts = site.asked.filter(q => q.includes("/download/"));
    check(`${kind}: loaded, going on where it broke off`, parts.length === 2 && / bytes=[1-9]/.test(parts[1]), parts.map(q => q.split(" ")[1]).join(", "));
    check(`${kind}: GitHub is asked for the fingerprint again at the click`, site.asked.filter(q => q.startsWith("/tags/")).length === 2);
    const now = ended && sha(exe);
    check(`${kind}: another version stands in its place when it ends`, !!ended && now !== before, `${((ended - t0) / 1000).toFixed(1)} s after the click`);
    if (kind === "bad") {
      for (let i = 0; i < 70 && sha(exe) !== before; i++) await sleep(1000);
      check("bad: it did start", existsSync(join(folder, "ran-bad")));
      check("bad: the one before is back, because the new one does not stay", sha(exe) === before && !left().length, `${Math.round((Date.now() - ended) / 1000)} s later`);
    } else {
      const lives = () => run("ps", ["-axo", "comm="]).split("\n").includes(exe);
      for (let i = 0; i < 100 && !(lives() && !left().length); i++) await sleep(100);
      check(`${kind}: it is open again, and nothing of the old one is left`, lives() && !left().length, `${((Date.now() - ended) / 1000).toFixed(1)} s after the end of the old one`);
      if (real) check("real: it is the one from the image", now === sha("dist/Rah.app/Contents/MacOS/Rah"));
    }
  }
  if (failed) console.log(readFileSync(join(data, "rah.log"), "utf8").split("\n").filter(l => /update/.test(l)).join("\n"));
  site.close(); await sleep(300);
}

const asksHere = port => { const exe = join(tmp, `asks-${port}`); run("go", ["build", ...(real ? ["-tags", "production"] : []), "-ldflags", flags(ip, port + 100), "-o", exe, "."]); return exe; };
if (real) {
  run("cp", [asksHere(8881), "/Applications/Rah.app/Contents/MacOS/Rah"]); run("codesign", ["--force", "--sign", "-", "--identifier", "app.rah", "/Applications/Rah.app"]);
  await once("real", resolve("dist/Rah.dmg"), 8881, "/Applications");
} else {
  await Promise.all(["good", "dead", "bad"].map((kind, i) => { const folder = join(tmp, `place-${kind}`); app(join(folder, "Rah.app"), asksHere(8881 + i)); return once(kind, dummy(kind), 8881 + i, folder); }));
}
rmSync(tmp, { recursive: true, force: true });
console.log(failed ? `${failed} checks failed` : "all checks passed");
process.exit(failed ? 1 : 0);
