// A pretend GitHub for one version that is not out. It answers what engine/update.go asks for: which version is the newest, what is in it, and
// its file, from anywhere in it. The first download breaks off in the middle, as they do on a weak line.
import { createServer } from "node:http";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { basename } from "node:path";

export function github(file, version, ip, port) {
  const all = readFileSync(file), name = basename(file), hash = createHash("sha256").update(all).digest("hex"), asked = [];
  let broken = false;
  const server = createServer((q, r) => {
    asked.push(`${q.url} ${q.headers.range ?? ""}`.trim());
    if (q.url === "/releases/latest") return r.writeHead(302, { Location: `http://${ip}:${port}/releases/tag/v${version}` }).end();
    if (q.url === `/tags/v${version}`) return r.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify({ body: "- **New:** all of it.\n\nInstall it over the old version.", assets: [{ name, size: all.length, digest: `sha256:${hash}` }] }));
    if (q.url !== `/releases/download/v${version}/${name}`) return r.writeHead(404).end();
    const from = Number(/^bytes=(\d+)-/.exec(q.headers.range ?? "")?.[1] ?? 0), part = all.subarray(from);
    r.writeHead(206, { "Content-Range": `bytes ${from}-${all.length - 1}/${all.length}`, "Content-Length": part.length });
    if (broken) return r.end(part);
    broken = true;
    r.write(part.subarray(0, all.length >> 1), () => setTimeout(() => r.destroy(), 1500));
  });
  return new Promise(ready => server.listen(port, ip, () => ready({ asked, hash, size: all.length, close: () => server.close() })));
}

// How a copy is built that asks there.
export const flags = (ip, port) => `-X rah/engine.askedAt=http://${ip}:${port}/releases -X rah/engine.factsAt=http://${ip}:${port}/tags/v`;
