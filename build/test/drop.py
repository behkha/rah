#!/usr/bin/env python3
"""What happened when "the connection dropped"? Puts Rah's log beside what macOS wrote down by itself.

  python3 build/test/drop.py              the last ten minutes
  python3 build/test/drop.py 25           the last 25 minutes
  python3 build/test/drop.py 12:00 12:10  today between these times

macOS keeps its own records for about half a day. They show what no program sees from the inside:
- the line went silent: programs knocked and nobody answered, whatever Rah did. Wi-Fi, router or operator.
- a name got no answer while others did: a lookup went astray inside Rah. The name itself is only a mark, the same for
  the same name; its length is given.
- the virtual card came or went: Rah connected or disconnected."""
import bisect, datetime as dt, os, re, subprocess, sys
from concurrent.futures import ThreadPoolExecutor

now, args = dt.datetime.now(), sys.argv[1:]
if len(args) == 2:
    a, b = (now.replace(hour=int(t[:2]), minute=int(t[3:5]), second=0, microsecond=0) for t in args)
else:
    a, b = now - dt.timedelta(minutes=float(args[0]) if args else 10), now
day, first, last = a.strftime("%Y-%m-%d"), a.strftime("%H:%M:%S"), b.strftime("%H:%M:%S")


def records(what):
    out = subprocess.run(["/usr/bin/log", "show", "--start", f"{day} {first}", "--end", f"{day} {last}", "--style", "compact", "--info", "--predicate", what],
                         capture_output=True, text=True, errors="replace").stdout
    got = []
    for l in out.splitlines():
        if re.match(r"\d{4}-\d\d-\d\d ", l):
            got.append(l[11:])
        elif got:
            got[-1] += " | " + l
    return got


def secs(t): return int(t[:2]) * 3600 + int(t[3:5]) * 60 + float(t[6:12])


with ThreadPoolExecutor() as pool:
    tcp, card, line, names = pool.map(records, (
        'process == "kernel" AND subsystem == "com.apple.xnu.net.tcp" AND eventMessage CONTAINS "interface: en"',
        'process == "kernel" AND eventMessage BEGINSWITH "utun" AND (eventMessage CONTAINS "attached (" OR eventMessage CONTAINS "detaching")',
        'process == "configd" AND (eventMessage CONTAINS "link INACTIVE" OR eventMessage CONTAINS "link ACTIVE" OR eventMessage CONTAINS "DHCP en")',
        'process == "mDNSResponder" AND (eventMessage CONTAINS "-byte query #" OR eventMessage CONTAINS "-byte response from")'))

print(f"== {day} {first} to {last}\n== Rah's log")
cards = set()  # what Rah's virtual card was called; up to 1.2.1 it had a high number and the log did not say it
folder = os.environ.get("RAH_DATA") or os.path.expanduser("~/Library/Application Support/Rah")
for f in ("rah.1.log", "rah.log"):
    try:
        for l in open(os.path.join(folder, f), errors="replace"):
            cards.update(re.findall(r"the virtual card is (utun\d+)", l))
            if f"{day} {first}" <= l[:19] <= f"{day} {last}":
                print("  " + l[11:].rstrip())
    except FileNotFoundError:
        pass

print("== virtual card")
for l in card:
    m = re.search(r"(utun\d+)\S*:? (attached|detaching)", l)
    if m and (m[1] in cards or len(m[1]) > 6):
        print("  " + l[:10], m[1], {"attached": "came", "detaching": "went"}[m[2]])

print("== line")
for l in line:
    m = re.search(r"(en\d+ link (?:IN)?ACTIVE|DHCP en\d+: status = '(?!success)[^']*')", l)
    if m:
        print("  " + l[:10], m[1])
knocks, silent = {}, []
for l in tcp:
    m, t = re.search(r"so_gencnt: (\d+)", l), l[:12]
    if not m:
        continue
    if "tcp connect outgoing" in l:
        knocks[m[1]] = t
    elif m[1] in knocks and ("tcp connected" in l or "tcp_connection_summary (" in l):
        t0, refused = knocks.pop(m[1]), "so_error: 61" in l
        if secs(t) - secs(t0) > 3 and not refused:
            silent.append((secs(t0), secs(t), t0, t))
silent.sort()
spans = []
for s in silent:  # knocks that overlap are one silence
    if spans and s[0] <= spans[-1][1]:
        spans[-1] = (spans[-1][0], max(spans[-1][1], s[1]), spans[-1][2], max(spans[-1][3], s[3]), spans[-1][4] + 1)
    else:
        spans.append((*s, 1))
for s in spans:
    if s[4] > 2:  # a single one is a dead site
        print(f"  {s[2][:10]} to {s[3][:10]} silent: {s[4]} connections waited 3 to {max(e - b for b, e, *_ in silent if s[0] <= b <= s[1]):.0f} s for an answer")

print("== names without an answer")
asked, good = {}, []
for l in names:
    m = re.search(r"\[Q(\d+)\] Sent (\d+)-byte query #(\d+) to <ipv4:([^>]+)>.*?id: 0x(\w+).*?<dn:([^>]+)> IN (\w+)", l)
    if m:
        q = asked.setdefault((m[1], m[5], m[6]), {"t": l[:12], "len": int(m[2]) - 18, "server": m[4], "answer": None})
        q["tries"], q["last"] = int(m[3]), l[:12]
        continue
    m = re.search(r"\[Q(\d+)\] Received \w+ \d+-byte response from .*?id: 0x(\w+).*?flags: 0x\w+ \([^)]*?(\w+)\).*?<dn:([^>]+)>", l)
    if m and (m[1], m[2], m[4]) in asked:
        q = asked[m[1], m[2], m[4]]
        q["answer"] = q["answer"] or (l[:12], m[3])
        if m[3] != "ServFail":
            good.append(secs(l[:12]))
good.sort()
gone, waited = [], 0  # when there was no way out at all: the line silent, or the card down
for s in spans:
    if s[4] > 2:
        gone.append((s[0] - 15, s[1] + 15))
for (_, _, name), q in sorted(asked.items(), key=lambda x: x[1]["t"]):
    start, end = secs(q["t"]), secs(q["answer"][0] if q["answer"] else q["last"])
    if end - start <= 4 and not (q["answer"] and q["answer"][1] == "ServFail"):
        continue
    if sum(max(0, min(y, end) - max(x, start)) for x, y in gone) > (end - start) / 2:
        waited += 1
        continue
    others = bisect.bisect(good, end) - bisect.bisect(good, start)
    print(f"  {q['t'][:10]} {name} ({q['len']} letters): {'late' if q['answer'] else 'never answered'}, asked {q['tries']} times in {end - start:.0f} s;"
          f" {others} other questions were answered meanwhile" + ("  <-- lost inside Rah" if others > 9 and not q["answer"] else ""))
if waited:
    print(f"  {waited} more waited because the line was silent")
print(f"  {len(asked)} questions in all, {sum(1 for q in asked.values() if q['answer'])} answered")
