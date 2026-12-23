#!/usr/bin/env python3
"""Drives the engine through what people do: connect, stop, change their minds, lose a config, press everything twice.

  python3 build/test/flows.py [links file]      default: the app's configs.txt

It builds the development server with the race detector and talks to it as the window does. In that mode the app changes
nothing on the computer: no helper, no proxy setting, no name server. The connections it makes are real, so it needs
links that work on the present network. Two halves run beside each other, each with a server of its own: about four
minutes."""
import json, os, pathlib, subprocess, sys, tempfile, threading, time, urllib.request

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


p = boot()
s, t = until(lambda s: s["network"], 20)
show("network recognised", s, t, s and s["network"]["name"])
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
    key = nobody()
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

    # One used to crash the core, the other to keep it busy for ever.
    hostile = ["vless://11111111-1111-4111-8111-111111111111@192.0.2.8:443?type=tcp&security=reality&pbk=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA&sni=x.com&spx=%2F%25zz#spider",
               "vless://11111111-1111-4111-8111-111111111111@192.0.2.9:443?type=xhttp&security=tls&sni=x.com&extra=%7B%22sessionIDTable%22%3A%22abcdefgh%22%2C%22sessionIDLength%22%3A%221-2147483647%22%7D#endless"]
    do("add", text="\n".join(hostile))
    do("find")
    time.sleep(20)
    s = state()
    show("two hostile links do not bring it down", s["phase"] == "on" and s["find"])
    do("stopfind")
    s, t = until(lambda s: not s["find"], 10)
    show("and the search can still be stopped", s, t)
    p.terminate()
    p.wait()
    time.sleep(1)
    (DATA / "state.json").write_text("{broken")
    p = boot()
    show("a damaged file falls back on the copy", len(state()["configs"]) >= n)
    p.terminate()
    p.wait()

for f in DATA.iterdir():
    f.unlink()  # it held the links
print("data races reported (those inside xray-core are known):", LOG.read_text().count("DATA RACE"), LOG)
print("all passed" if not failed else "FAILED: " + "; ".join(failed))
sys.exit(bool(failed))
