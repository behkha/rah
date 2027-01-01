// Has Rah on a Mac update itself and looks what stands in its place afterwards.
//
//   node build/test/update.mjs          a minute, with little programs in place of the new versions, in a folder of its own
//   node build/test/update.mjs real     with dist/Rah.dmg and /Applications/Rah.app, which it overwrites: for GitHub's Mac, not for one in use
//
// The copy under test asks a pretend GitHub on this computer (github.mjs). The released program cannot be told to.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { networkInterfaces, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { flags, github } from "./github.mjs";

process.chdir(resolve(import.meta.dirname, "../.."));
const real = process.argv[2] === "real", sleep = ms => new Promise(r => setTimeout(r, ms)), run = (...a) => execFileSync(...a, { stdio: ["ignore", "pipe", "pipe"], encoding: "utf8" });
const tmp = realpathSync(mkdtempSync(join(tmpdir(), "rah-update-"))), ip = Object.entries(networkInterfaces()).filter(([n]) => n.startsWith("en")).flatMap(([, a]) => a).find(a => a.family === "IPv4" && !a.internal).address;
const sha = f => createHash("sha256").update(readFileSync(f)).digest("hex"), version = real ? run("plutil", ["-extract", "CFBundleShortVersionString", "raw", "-o", "-", "dist/Rah.app/Contents/Info.plist"]).trim() : "99.0.0";
let failed = 0; const check = (name, ok, more = "") => { if (!ok) failed++; console.log(`${ok ? "PASS" : "FAIL"}  ${name}${more !== "" ? "  | " + more : ""}`); };

function app(at, exe, version = "1.0") {
  mkdirSync(join(at, "Contents/MacOS"), { recursive: true }); run("cp", [exe, join(at, "Contents/MacOS/Rah")]);
  writeFileSync(join(at, "Contents/Info.plist"), `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>app.rah.try</string><key>CFBundleExecutable</key><string>Rah</string><key>CFBundlePackageType</key><string>APPL</string><key>CFBundleShortVersionString</key><string>${version}</string><key>LSMinimumSystemVersion</key><string>13.0</string><key>LSUIElement</key><true/></dict></plist>`);
  run("codesign", ["--force", "--sign", "-", "--identifier", "app.rah.try", at]);
}
// What the new version does when it is started. With "says" and "throwsAway" it does what engine/update_darwin.go does, only sooner.
const says = `here := strconv.Itoa(os.Getpid()) + "\\n"; for _, d := range old { os.WriteFile(filepath.Join(d, "runs"), []byte(here), 0o600) }`;
const throwsAway = `for _, d := range old { os.Rename(d, filepath.Join(beside, ".rah-gone")); os.RemoveAll(filepath.Join(beside, ".rah-gone")) }; time.Sleep(6 * time.Second)`;
const kinds = {
  good: `${says}; time.Sleep(3 * time.Second); ${throwsAway}`,
  hand: `${says}; ${throwsAway}`,
  bad: `${says}; time.Sleep(3 * time.Second)`, // it opens and falls over a moment later
  gone: "", // it falls over at once
  dead: "", // it cannot run at all, and does not get as far as this
};
function dummy(kind) {
  const dir = join(tmp, kind); mkdirSync(dir);
  writeFileSync(join(dir, "main.go"), `package main
import ("fmt"; "os"; "path/filepath"; "strconv"; "strings"; "time")
var _, _ = fmt.Println, time.Now
func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" { ${kind === "dead" ? "os.Exit(3)" : `fmt.Println("${version}")`}; return }
	self, _ := os.Executable()
	beside := filepath.Join(filepath.Dir(self), "../../..")
	os.WriteFile(filepath.Join(beside, "ran"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	var old []string
	list, _ := os.ReadDir(beside); for _, e := range list { if strings.HasPrefix(e.Name(), ".rah-before-") { old = append(old, filepath.Join(beside, e.Name())) } }
	${kinds[kind]}
}`);
  run("go", ["build", "-o", join(dir, "exe"), join(dir, "main.go")]);
  app(join(dir, "image/Rah.app"), join(dir, "exe"), version);
  run("hdiutil", ["create", "-quiet", "-ov", "-volname", "Rah", "-fs", "HFS+", "-srcfolder", join(dir, "image"), join(dir, "Rah.dmg")]);
  return join(dir, "Rah.dmg");
}

async function once(kind, image, port, folder) {
  const site = await github(image, version, ip, port + 100), at = join(folder, "Rah.app"), exe = join(at, "Contents/MacOS/Rah"), before = sha(exe), data = join(tmp, `data-${kind}`);
  const ask = async (path, body) => (await fetch(`http://127.0.0.1:${port}${path}`, body && { method: "POST", headers: { "X-Rah": "1" }, body: JSON.stringify(body) })).json();
  const until = async (f, secs) => { for (let i = 0; i < secs * 5; i++) { try { const s = await ask("/api/state"); if (f(s)) return s; } catch { } await sleep(200); } };
  const start = () => { const p = spawn(exe, ["serve"], { env: { ...process.env, RAH_DATA: data, RAH_PORT: String(port) }, stdio: "ignore" }); p.on("exit", () => { p.ended = Date.now(); }); return p; };
  const left = () => readdirSync(folder).filter(n => n.startsWith(".rah-before-")), tags = () => site.asked.filter(q => q.startsWith("/tags/")).length;
  if (kind === "good") { // any program of the same person can write there. This says that another file is the right one
    mkdirSync(data); writeFileSync(join(data, "state.json"), JSON.stringify({ release: { version, size: 5, hash: "0".repeat(64) } }));
  }
  let p = start(), s = await until(s => s.here, 40);
  if (kind === "good") check("good: what the disk says about it is not enough to click on", (s = await until(s => s.update, 5)) && !tags());
  else {
    await ask("/api/do", { do: "look" }); s = await until(s => s.update?.size, 20);
    check(`${kind}: the newer version is offered with its size and what is new`, s?.update?.size === site.size && s.update.notes === "- **New:** all of it.", s?.update && `${s.update.version}, ${s.update.size} bytes`);
  }
  if (kind === "hand") chmodSync(folder, 0o555); // nothing can be put there
  const t0 = Date.now(); await ask("/api/do", { do: "update" });
  const open = () => run("hdiutil", ["info"]).split("================").filter(x => x.includes(data)).map(x => x.match(/\/dev\/disk\d+/)?.[0]);
  if (kind === "dead") {
    s = await until(s => s.update?.trouble, 60);
    check("dead: a version that does not run here does not get the place", sha(exe) === before && !p.ended && !left().length, s?.update?.trouble);
    check("dead: nor is it handed over for the way by hand", /does not run on this Mac/.test(s?.update?.trouble) && !open().length);
    p.kill();
  } else {
    if (kind === "hand") {
      s = await until(s => s.update?.trouble, 60); for (let i = 0; i < 30 && !open().length; i++) await sleep(500);
      check("hand: where it cannot take the place itself, the disk image is open", /drag the new one/.test(s?.update?.trouble) && open().length === 1 && !p.ended, s?.update?.trouble);
      chmodSync(folder, 0o755); await ask("/api/do", { do: "update" });
    }
    for (let i = 0; i < 600 && !p.ended; i++) await sleep(100);
    const parts = site.asked.filter(q => q.includes("/download/"));
    check(`${kind}: loaded, going on where it broke off`, parts.length === 2 && / bytes=[1-9]/.test(parts[1]), parts.map(q => q.split(" ")[1]).join(", "));
    check(`${kind}: GitHub has said once in this run what the right file is`, tags() === 1);
    const now = p.ended && sha(exe);
    check(`${kind}: another version stands in its place when it ends`, !!p.ended && now !== before, `${((p.ended - t0) / 1000).toFixed(1)} s after the click`);
    if (kind === "bad" || kind === "gone") {
      for (let i = 0; i < 90 && sha(exe) !== before; i++) await sleep(500);
      check(`${kind}: it did start, and the one before is back because it did not stay`, existsSync(join(folder, "ran")) && sha(exe) === before, `${Math.round((Date.now() - p.ended) / 1000)} s later`);
      await sleep(1500); p = start(); s = await until(s => s.note, 10);
      check(`${kind}: which says so and tidies up`, /^Rah 99\.0\.0 did not stay open on this Mac/.test(s?.note?.text) && !left().length, s?.note?.text); p.kill();
    } else {
      const pid = () => { try { return Number(real ? run("ps", ["-axo", "pid=,comm="]).split("\n").find(l => l.endsWith(` ${exe}`))?.trim().split(" ")[0] : readFileSync(join(folder, "ran"), "utf8")); } catch { } };
      const lives = () => { try { return !!pid() && process.kill(pid(), 0); } catch { return false; } };
      if (kind === "quit") { // the person ends it right after the update, before it has thrown the old one away
        for (let i = 0; i < 100 && !lives(); i++) await sleep(100);
        await sleep(2500); const had = left().length; run(exe, ["--quit"]);
        for (let i = 0; i < 100 && lives(); i++) await sleep(100);
        await sleep(5000);
        check("quit: whoever quits it right after keeps the new version, and it stays closed", had === 1 && !lives() && !left().length && now === sha(exe) && sha(exe) === sha("dist/Rah.app/Contents/MacOS/Rah"), `${had} before, ${left().length} after, ${lives() ? "open" : "closed"}`);
        run("codesign", ["--verify", "--deep", "--strict", at]);
        site.close(); return;
      }
      let first = 0; for (let i = 0; i < 400 && !(lives() && !left().length); i++) { if (!first && lives()) first = Date.now(); await sleep(100); }
      check(`${kind}: it is open again, and in the end nothing of the old one is left`, lives() && !left().length, `open ${(((first || Date.now()) - p.ended) / 1000).toFixed(1)} s after the end of the old one, tidy after ${((Date.now() - p.ended) / 1000).toFixed(1)} s`);
      if (real) check("real: it is the one from the image", now === sha("dist/Rah.app/Contents/MacOS/Rah"));
      for (const d of open()) spawnSync("hdiutil", ["detach", "-quiet", "-force", d]);
    }
  }
  if (failed) try { console.log(readFileSync(join(data, "rah.log"), "utf8").split("\n").filter(l => /update/.test(l)).join("\n")); } catch { }
  site.close(); await sleep(300);
}

// One build does for all: only the port it asks at is another one, and that has as many digits.
let built; const asksHere = port => {
  if (!built) { run("go", ["build", ...(real ? ["-tags", "production"] : []), "-ldflags", `${flags(ip, 9981)}${real ? " -X rah/engine.Version=0.9" : ""}`, "-o", join(tmp, "asks"), "."]); built = readFileSync(join(tmp, "asks")); }
  const exe = join(tmp, `asks-${port}`), b = Buffer.from(built); for (let i = 0; (i = b.indexOf(`${ip}:9981/`, i)) >= 0; i++) b.write(`${ip}:${port + 100}/`, i); writeFileSync(exe, b, { mode: 0o755 }); return exe;
};
if (real) {
  run("cp", [asksHere(9881), "/Applications/Rah.app/Contents/MacOS/Rah"]); run("codesign", ["--force", "--sign", "-", "--identifier", "app.rah", "/Applications/Rah.app"]);
  await once("real", resolve("dist/Rah.dmg"), 9881, "/Applications");
  run("/Applications/Rah.app/Contents/MacOS/Rah", ["--quit"]); await sleep(4000);
  run("cp", [asksHere(9882), "/Applications/Rah.app/Contents/MacOS/Rah"]); run("codesign", ["--force", "--sign", "-", "--identifier", "app.rah", "/Applications/Rah.app"]);
  await once("quit", resolve("dist/Rah.dmg"), 9882, "/Applications");
} else {
  await Promise.all(Object.keys(kinds).map((kind, i) => { const folder = join(tmp, kind === "good" ? 'جای [خوب] "Zoë" $1' : `place-${kind}`); app(join(folder, "Rah.app"), asksHere(8881 + i)); return once(kind, dummy(kind), 8881 + i, folder); }));
}
rmSync(tmp, { recursive: true, force: true });
console.log(failed ? `${failed} checks failed` : "all checks passed");
process.exit(failed ? 1 : 0);
