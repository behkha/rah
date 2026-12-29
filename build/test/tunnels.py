#!/usr/bin/env python3
"""Shows which tunnel an app, a site and an address take, by the logs of two far ends on this computer.

  python3 build/test/tunnels.py

It runs beside the installed app and changes nothing on the computer. It takes about a minute and a half and needs internet."""
import json, os, pathlib, signal, subprocess, sys, tempfile, time, urllib.request

APP, TMP, PORT = pathlib.Path(__file__).resolve().parents[2], pathlib.Path(tempfile.mkdtemp(prefix="rah-tunnels-")), "8875"
DATA, failed, ends = TMP / "data", [], {}
DATA.mkdir()
builds = [subprocess.Popen(["go", "build", *what], cwd=APP, stderr=subprocess.DEVNULL) for what in (["-race", "-o", TMP / "rah-dev", "."], ["-tags", "lab", "-o", TMP / "farend", "./cmd/farend"])]
if any([b.wait() for b in builds]):
    sys.exit("it does not build")


def far(name, up):
    (TMP / name).mkdir(exist_ok=True)
    ends[name] = subprocess.Popen([TMP / "farend", TMP / name, str(up)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def links(name): return [l.replace("#try", f"#{name}") for l in (TMP / name / "configs.txt").read_text().splitlines() if "dead" not in l]
def log(name): return (TMP / name / "farend.log").read_text()


def http(path, body=None):
    r = urllib.request.Request(f"http://127.0.0.1:{PORT}{path}", json.dumps(body).encode() if body else None, {"X-Rah": "1", "Content-Type": "application/json"} if body else {})
    return json.load(urllib.request.urlopen(r, timeout=40))


def state(): return http("/api/state")
def do(cmd, **more): return http("/api/do", {"do": cmd, **more})
def side(s, way="tunnel2"): return next((t["state"] for t in s["tunnels"] if t["way"] == way), None)


def until(test, secs):
    t = time.time()
    while time.time() - t < secs:
        s = state()
        if test(s):
            return s, time.time() - t
        time.sleep(.2)
    return None, secs


def show(name, ok, more=""):
    print(f"{'PASS' if ok else 'FAIL'}  {name}  {more}", flush=True)
    if not ok:
        failed.append(name)


def ask(host, *more):
    """Opens a page on a host and says through which far ends it went, and curl's answer."""
    was, port = {n: len(log(n)) for n in ("one", "two")}, json.loads((DATA / "state.json").read_text())["port"]
    r = subprocess.run(["curl", "-s", "-m", "12", "-o", "/dev/null", "-w", "%{http_code} %{time_total}", "-x", f"socks5h://127.0.0.1:{port}", *more, f"https://{host}/"], capture_output=True, text=True).stdout.split()
    time.sleep(.3)
    return "+".join(n for n in was if f":{host}:443" in log(n)[was[n]:]) or "none", r


def ready(): return until(lambda s: s["phase"] == "on" and all(t["state"] == "on" for t in s["tunnels"]), 60)


far("one", 0), far("two", 1000)
time.sleep(3)
p = subprocess.Popen([TMP / "rah-dev", "serve"], env={**os.environ, "RAH_DATA": str(DATA), "RAH_PORT": PORT}, stdout=(TMP / "server.log").open("w"), stderr=subprocess.STDOUT)
try:
    for _ in range(60):
        try:
            state()
            break
        except OSError:
            time.sleep(.3)
    do("add", text="\n".join(links("one") + links("two")))
    confs = {c["name"]: c["key"] for c in state()["configs"]}
    one, two = ([k for n, k in confs.items() if n.startswith(x)] for x in ("one", "two"))
    show("three configs from each far end", len(one) == len(two) == 3, confs.keys())
    until(lambda s: s["network"], 20)
    do("use", key=one[0])
    s, t = until(lambda s: s["phase"] == "on", 60)
    show("connected", s, f"{t:.1f}s")
    show("a rule for a tunnel that is not there is refused", do("rules", text="example.com", way="tunnel2").get("error"))
    show("a tunnel without configs, too", do("tunnel", name="Work", keys=[]).get("error"))
    way = do("tunnel", name="Work", keys=two)["text"]
    s, t = ready()
    show("the extra tunnel finds its way", s, f"{t:.1f}s {s and s['tunnels']}")
    do("rules", text="example.com 1.0.0.1", way=way)
    s, t = ready()
    show("up again after the rules", s, f"{t:.1f}s")
    for host, want in (("example.com", "two"), ("www.example.com", "two"), ("1.0.0.1", "two"), ("example.net", "one"), ("1.1.1.1", "one")):
        got = ask(host)
        show(f"{host} goes through {want}", got[0] == want, got)
    # With a rule for an address names are looked up first. Where 1.1.1.1 is shut on the line, as the far ends are, that takes seconds.
    do("rules", text="1.0.0.1", way=""), do("rules", rules=[{"kind": "app", "name": "curl"}], way=way)
    ready()
    got = ask("example.net")
    show("the app curl goes through two", got[0] == "two", got)
    do("rules", text="example.org", way="tunnel"), do("rules", text="example.com", way="block")
    ready()
    got = ask("example.org"), ask("example.com")
    show("a site with the main tunnel does not follow the app", got[0][0] == "one", got[0])
    show("a blocked one goes nowhere", got[1][0] == "none", got[1])
    do("rules", rules=[{"kind": "app", "name": "curl"}], way=""), do("rules", text="example.com", way=way)
    ready()

    # The second far end dies, while something long runs through the first.
    port = json.loads((DATA / "state.json").read_text())["port"]
    long = subprocess.Popen(["curl", "-s", "-m", "150", "--limit-rate", "100k", "-o", "/dev/null", "-w", "%{exitcode} %{size_download}", "-x", f"socks5h://127.0.0.1:{port}", "https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.6.tar.xz"], stdout=subprocess.PIPE, text=True)
    time.sleep(3)
    ends["two"].kill(), ends["two"].wait()
    s, t = until(lambda s: side(s) == "waiting", 90)
    show("a dead tunnel is noticed, the main one stays on", s and s["phase"] == "on", f"{t:.1f}s")
    got = ask("example.com")
    show("its site goes nowhere, and at once", got[0] == "none" and got[1][0] == "000" and float(got[1][1]) < 2, got)
    show("the others go on", ask("example.net")[0] == "one")
    do("borrow", key=way)
    s, t = until(lambda s: side(s) == "main", 40)
    got = ask("example.com")
    show("it borrows the main tunnel when asked to", s and got[0] == "one", (f"{t:.1f}s", got))
    do("use", key=one[1])
    until(lambda s: s["phase"] == "on" and s["now"]["config"] == one[1], 40)
    s, t = until(lambda s: side(s) == "main", 40)
    got = ask("example.com")
    show("and moves along with it", s and got[0] == "one", got)
    do("disconnect"), until(lambda s: s["phase"] == "off", 15), do("connect")
    s, t = until(lambda s: s["phase"] == "on" and side(s) == "waiting", 60)
    show("off and on again it waits: borrowing was for that time only", s and ask("example.com")[0] == "none", f"{t:.1f}s")
    do("lend", on=True)
    s, t = until(lambda s: side(s) == "main", 40)
    show("with the setting on it borrows by itself", s and ask("example.com")[0] == "one", f"{t:.1f}s")
    do("lend", on=False)
    s, t = until(lambda s: side(s) == "waiting", 40)
    show("and no longer once it is off", s and ask("example.com")[0] == "none", f"{t:.1f}s")
    links_two = links("two")
    long.kill()

    # It gets other configs: only this tunnel moves.
    long = subprocess.Popen(["curl", "-s", "-m", "25", "--limit-rate", "100k", "-o", "/dev/null", "-w", "%{exitcode} %{size_download}", "-x", f"socks5h://127.0.0.1:{port}", "https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.6.tar.xz"], stdout=subprocess.PIPE, text=True)
    time.sleep(3)
    do("tunnel", key=way, name="Office", keys=[one[2]])
    s, t = until(lambda s: side(s) == "on", 40)
    show("with other configs it is on again, under its new name", s and s["tunnels"][0]["name"] == "Office" and ask("example.com")[0] == "one", f"{t:.1f}s")
    got = long.communicate()[0]
    show("a download through the main tunnel went on meanwhile", got.startswith("28 ") and int(got.split()[1]) > 1.5e6, got)
    do("remove", key=one[2])
    s, t = until(lambda s: side(s) == "waiting", 40)
    show("without a config left it waits", s and not s["tunnels"][0]["configs"] and ask("example.com")[0] == "none", f"{t:.1f}s")
    for i in range(3):
        do("tunnel", name=f"T{i}", keys=[one[0]])
    show("a fifth extra tunnel is refused", do("tunnel", name="T9", keys=[one[0]]).get("error"))
    s, t = until(lambda s: s["phase"] == "on" and all(side(s, f"tunnel{i}") == "on" for i in (3, 4, 5)), 60)
    show("three more run beside it", s, f"{t:.1f}s")
    # A wider rule that skips the tunnel must not get what the removed one had.
    do("rules", text="example.com", way="direct"), do("rules", rules=[{"kind": "site", "name": "www.example.com"}], way=way), do("untunnel", key=way)
    s, t = until(lambda s: s["phase"] == "on" and side(s) is None, 40)
    show("a removed tunnel leaves its rules to the main one", s and any(r["name"] == "www.example.com" and r["way"] == "tunnel" for r in s["rules"]) and ask("www.example.com")[0] == "one", f"{t:.1f}s")
finally:
    p.send_signal(signal.SIGTERM), p.wait()
    for e in ends.values():
        e.kill()
text = (DATA / "rah.log").read_text()
show("the log names no tunnel, site or config", not [w for w in ("Work", "Office", "example.", "one tcp", "two ws") if w in text])
print("data races (those inside xray-core are known):", (TMP / "server.log").read_text().count("DATA RACE"), TMP)
print("all passed" if not failed else "FAILED: " + "; ".join(failed))
sys.exit(bool(failed))
