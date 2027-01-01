#!/usr/bin/env python3
"""Drives the engine through what people do: connect, stop, change their minds, lose a config, press everything twice.

  python3 build/test/flows.py [links file]      default: the app's configs.txt

It builds the development server with the race detector and talks to it as the window does. In that mode the app changes
nothing on the computer: no helper, no proxy setting, no name server. The connections it makes are real, so it needs
links that work on the present network. Two halves run beside each other, each with a server of its own: about three
minutes."""
import base64, ipaddress, json, os, pathlib, re, socket, subprocess, sys, tempfile, threading, time, urllib.parse, urllib.request

APP = pathlib.Path(__file__).resolve().parents[2]
if len(sys.argv) < 4:  # start both halves
    links = pathlib.Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else APP / "configs.txt"
    exe = pathlib.Path(tempfile.mkdtemp(prefix="rah-flows-")) / "rah-dev"
    subprocess.run(["go", "build", "-race", "-o", exe, "."], cwd=APP, check=True, stderr=subprocess.DEVNULL)
    halves = [subprocess.Popen([sys.executable, __file__, links, exe, h]) for h in ("wishes", "search")]
    sys.exit(max([h.wait() for h in halves]))

LINKS, EXE, HALF = pathlib.Path(sys.argv[1]).read_text(), sys.argv[2], sys.argv[3]
PORT = {"wishes": "8873", "search": "8874"}[HALF]
TMP = pathlib.Path(tempfile.mkdtemp(prefix="rah-flows-"))
DATA, LOG = TMP / "data", TMP / "server.log"
DATA.mkdir()
failed = []


def http(path, body=None):
    head = {"X-Rah": "1", "Content-Type": "application/json"} if body else {}
    r = urllib.request.Request(f"http://127.0.0.1:{PORT}{path}", json.dumps(body).encode() if body else None, head)
    return json.load(urllib.request.urlopen(r, timeout=40))


def state(): return http("/api/state")
def do(cmd, **more): return http("/api/do", {"do": cmd, **more})


def boot():
    p = subprocess.Popen([EXE, "serve"], env={**os.environ, "RAH_DATA": str(DATA), "RAH_PORT": PORT}, stdout=LOG.open("a"), stderr=subprocess.STDOUT)
    for _ in range(60):
        try:
            state()
            return p
        except OSError:
            time.sleep(.3)
    sys.exit("the development server does not start, see " + str(LOG))


def until(test, secs):
    t = time.time()
    while time.time() - t < secs:
        s = state()
        if test(s):
            return s, time.time() - t
        time.sleep(.2)
    return None, secs


def show(name, ok, t=0, more=""):
    print(f"{'PASS' if ok else 'FAIL'}  {HALF}: {name}  {t:.1f}s  {more}", flush=True)
    if not ok:
        failed.append(name)


def connected(name, secs=60):
    s, t = until(lambda s: s["phase"] == "on", secs)
    show(name, s, t, s and s["now"]["name"])


def off():
    do("disconnect")
    return until(lambda s: s["phase"] == "off" and not s["want"] and not s["find"], 15)


# Another program has the port that the first connection would like.
taken = socket.socket()
try:
    taken.bind(("127.0.0.1", 21080))
    taken.listen()
except OSError:
    pass  # one has it already: the installed app, or the other half

p = boot()
s, t = until(lambda s: s["network"], 20)
show("network recognised", s, t, s and s["network"]["name"])
half = {s["network"]["key"]} if s and "-" in s["network"]["key"] else set()  # abroad half of the public address is in it
t, r = time.time(), do("look")
s = state()
show("GitHub says which version is the newest", not r.get("error"), time.time() - t, r.get("error") or s["update"] and s["update"]["version"] or "this one")
do("connect")
s, t = until(lambda s: s["note"] and not s["want"], 8)
show("connect without configs says so and stays off", s and s["phase"] == "off", t, s and s["note"]["text"])
DEAD = "vless://11111111-1111-4111-8111-111111111111@192.0.2.7:443?type=tcp&security=none#nobody"


def nobody(): return next(c["key"] for c in state()["configs"] if c["name"] == "nobody")


def add_links():
    do("add", text=LINKS)
    n = len(state()["configs"])
    show("configs added", n > 0, 0, n)
    return n


if HALF == "wishes":
    r = do("add", text="http://example.com/sub")
    show("a subscription over http is refused", r["bad"] and not state()["subs"], 0, r["bad"] and r["bad"][0]["reason"])
    t = time.time()
    r = do("add", text="https://192.0.2.7/sub#My 100%")
    s = state()
    show("one that does not load is kept, under the name behind its #", "did not load" in r["error"] and [x["name"] for x in s["subs"]] == ["My 100%"], time.time() - t, s["subs"])
    do("removesub", key=s["subs"][0]["key"])
    show("and can be removed", not state()["subs"])

    do("add", text=DEAD)
    do("connect")
    s, t = until(lambda s: s["note"] and s["phase"] == "off", 120)
    show("nothing gets through: said so, and still wanted", s and s["want"], t, s and s["note"]["text"])
    s, t = until(lambda s: s["find"] or s["phase"] != "off", 15)
    show("then it pauses before the next try", not s, t)
    off()
    do("remove", key=nobody())

    add_links()
    do("connect")
    connected("first connect on an unknown network")
    show("the search goes on beside it", state()["find"] is not None)
    s, t = off()
    show("disconnect during the search", s, t)
    do("connect")
    time.sleep(.3)
    s, t = off()
    show("stop while connecting", s, t)
    do("find")
    time.sleep(1.5)
    do("connect")
    connected("connect while a search from the button runs")
    off()
    do("find")
    time.sleep(4)
    do("stopfind")
    do("connect")
    connected("stop looking, then connect at once")

    off()
    do("connect")
    threading.Thread(target=lambda: do("add", text=DEAD)).start()
    connected("configs change while connecting")
    until(lambda s: any(c["name"] == "nobody" for c in s["configs"]), 15)  # on a line that cuts resolvers off adding takes a moment
    key = nobody()
    off()
    do("find", keys=[key])
    do("connect")
    s, t = until(lambda s: s["note"] and s["phase"] == "off", 120)
    show("only a dead config chosen: said so, and the others offered", s and s["want"] and s["note"]["do"] == "all", t, s and s["note"]["text"])
    do("all")
    connected("then with all of them")
    s, kept = state(), json.loads((DATA / "state.json").read_text()).get("chosen")
    show("here all count from now on, elsewhere the choice does", kept and list(kept.values()) == [[key]] and all(c["chosen"] for c in s["configs"]))
    do("find", keys=[c["key"] for c in s["configs"]])
    do("stopfind")
    show("also after a search with all of them ticked", json.loads((DATA / "state.json").read_text()).get("chosen") == kept)
    do("use", key=key)
    s, t = until(lambda s: s["note"] and s["phase"] == "off", 60)
    show("a pinned dead config is named, and tried again later", s and s["want"], t, s and s["note"]["text"])
    do("remove", key=key)
    do("retry")
    connected("the pin on a removed config is dropped")
    for _ in range(6):
        do("connect")
        do("disconnect")
    do("connect")
    connected("many quick presses end connected")
    time.sleep(3)
    do("disconnect")
    do("connect")
    time.sleep(1)
    connected("off and on again in one breath")
    time.sleep(5)
    show("and it stays on", state()["phase"] == "on")
    key = state()["now"]["config"]
    do("use", key=key)
    connected("pinned to one that works")
    t = time.time()
    do("remove", key=key)
    show("a config is off the list at once", key not in [c["key"] for c in state()["configs"]], time.time() - t)
    s, t = until(lambda s: s["phase"] == "on" and s["now"]["config"] != key, 60)
    show("the one in use is removed: on with another, nothing pinned", s and not s["pinned"], t, s and s["now"]["name"])
    p.terminate()
    p.wait()

    # The same configs again, this time from two subscriptions.
    d = json.loads((DATA / "state.json").read_text())
    links, one, two = [l for l in LINKS.splitlines() if "://" in l], "https://192.0.2.7/1#One", "https://192.0.2.7/2#Two"
    d.update(links=[], hidden=[], subs=[one, two], subLinks={one: links[: len(links) // 2], two: links[len(links) // 2 :]}, subNames={one: "", two: ""}, subsAt=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()))
    (DATA / "state.json").write_text(json.dumps(d))
    p = boot()
    do("connect")
    connected("connected through a subscription")
    sub = next(c["sub"] for c in state()["configs"] if c["current"])
    do("removesub", key=sub)
    s, t = until(lambda s: s["phase"] == "on" and any(c["current"] for c in s["configs"]), 60)
    show("the subscription in use is removed: on with the other one", s and all(c["sub"] != sub for c in s["configs"]), t, s and s["now"]["name"])
    do("removesub", key=one if sub == two else two)
    s, t = until(lambda s: s["phase"] == "off" and not s["want"], 15)
    show("the last one is removed: off, and says why", s and not s["configs"] and s["note"], t, s and s["note"] and s["note"]["text"])
    p.terminate()
    p.wait()

if HALF == "search":
    n = add_links()
    do("connect")
    connected("first connect")
    do("forget", key=state()["network"]["key"])
    s, t = until(lambda s: not s["find"], 15)
    show("forgetting the network it is on ends the search there", s and s["phase"] == "on", t)
    do("find")

    s, t = until(lambda s: s["checked"] and not s["find"], 600)
    first = s and s["configs"][0]
    show("the search finishes", s, t, first and "%s %.0f down %.0f up" % (first["name"], first["down"], first["up"]))
    time.sleep(4)
    s = state()
    show("on the winner", s["phase"] == "on" and s["now"]["name"] == s["configs"][0]["name"], 0, (s["now"]["name"], s["note"] and s["note"]["text"]))

    do("ping")
    s, t = until(lambda s: not any(c.get("pinging") for c in s["configs"]), 60)
    show("every config has an answer to a ping or none, the one in use has one", s and all(c.get("ping") for c in s["configs"]) and next(c for c in s["configs"] if c["current"])["ping"] > 0, t, s and [c["ping"] for c in s["configs"]])
    known = {c["key"]: c["down"] for c in s["configs"] if c["state"] == "ok" and not c["current"]}
    some = list(known)[-1:]
    do("find", keys=some)
    s, t = until(lambda s: s["find"], 10)
    show("a search over one chosen config, the one in use beside it", s and len(s["find"]["rows"]) == len(some) + 1, t)
    show("no ping meanwhile", do("ping").get("error"))
    s, t = until(lambda s: not s["find"], 300)
    show("what is known about the others stays", s and all(c["down"] == known[c["key"]] for c in s["configs"] if c["key"] in known and c["key"] not in some) and sum(c["chosen"] for c in s["configs"]) == len(some), t, s and s["note"] and s["note"]["text"])

    # One used to crash the core, the other to keep it busy for ever.
    hostile = ["vless://11111111-1111-4111-8111-111111111111@192.0.2.8:443?type=tcp&security=reality&pbk=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&sni=x.com&spx=%2F%25zz#spider",
               "vless://11111111-1111-4111-8111-111111111111@192.0.2.9:443?type=xhttp&security=tls&sni=x.com&extra=%7B%22sessionIDTable%22%3A%22abcdefgh%22%2C%22sessionIDLength%22%3A%221-2147483647%22%7D#endless"]
    do("add", text="\n".join(hostile))
    do("ping")
    time.sleep(6)
    show("two hostile links do not bring it down with a ping", state()["phase"] == "on")
    do("find", keys=[c["key"] for c in state()["configs"]])
    time.sleep(20)  # the search may be over by then
    show("two hostile links do not bring it down", state()["phase"] == "on")
    do("find", keys=[c["key"] for c in state()["configs"]])
    time.sleep(3)
    running = state()["find"]
    do("stopfind")
    s, t = until(lambda s: not s["find"], 10)
    show("and a search can still be stopped", running and s, t)
    p.terminate()
    p.wait()
    time.sleep(1)
    (DATA / "state.json").write_text("{broken")
    p = boot()
    show("a damaged file falls back on the copy", len(state()["configs"]) >= n)
    p.terminate()
    p.wait()

log = (DATA / "rah.log").read_text()
told = [t for t in ("asked to connect", "shows on, was connecting", "search: ", "line: ") if t not in log]
show("the log tells what happened", not told, 0, told or f"{len(log.splitlines())} lines")
show("no connection was tried on a port that is taken", "did not start" not in log, 0, next((l[23:] for l in log.splitlines() if "did not start" in l), ""))
def private(links):
    """Everything in the links that must not turn up in the log: IDs, passwords, keys, servers, domains and the names."""
    out = set()
    for raw in links.splitlines():
        kind, _, rest = raw.partition("://")
        if kind in ("vmess", "ss"):  # the whole of it, or the part before the @, is Base64
            part = rest.split("#")[0].split("@")[0]
            try:
                text = base64.urlsafe_b64decode(part.replace("+", "-").replace("/", "_") + "==").decode()
                out |= {str(v) for k, v in json.loads(text).items() if k in ("id", "add", "host", "sni", "path", "ps")} if text.startswith("{") else set(re.split("[:@]", text)[1:])
            except ValueError:
                pass
        if rest and kind != "vmess":
            u = urllib.parse.urlsplit(raw)
            q = urllib.parse.parse_qs(u.query)
            out |= {urllib.parse.unquote(u.username or ""), urllib.parse.unquote(u.password or ""), u.hostname or "", urllib.parse.unquote(u.fragment)}
            out |= {v for k in ("sni", "host", "pbk", "sid", "obfs-password", "serviceName", "authority") for v in q.get(k, [])}
    return {x for x in out if len(x) > 5 and not x.startswith("192.168.")}


hidden = private(LINKS) | half
lines = [l.replace("edge ", "") if "edge " in l else l for l in log.splitlines()]  # a route's own Cloudflare address is meant to be there
edges = set(re.findall(r"edge ([\d.]+)", log))
seen = [x for x in hidden if x not in edges and any(x in l for l in lines)]
outside = [a for l in log.splitlines() for a in re.findall(r"(?<!edge )(?<![\d.])(\d+\.\d+\.\d+\.\d+)", l)
           if not ipaddress.ip_address(a).is_private and a not in ("1.1.1.1", "8.8.8.8")]
show("and gives away no ID, key, link, name, server or address", hidden and "://" not in log and not seen and not outside, 0, f"{len(hidden)} looked for" if not seen and not outside else (seen, outside))

for f in DATA.iterdir():
    f.unlink()  # it held the links
print("data races reported (those inside xray-core are known):", LOG.read_text().count("DATA RACE"), LOG)
print("all passed" if not failed else "FAILED: " + "; ".join(failed))
sys.exit(bool(failed))
