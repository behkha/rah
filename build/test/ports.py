#!/usr/bin/env python3
"""Does a name lookup get its answer when it leaves from a port that another program used a moment ago?

  python3 build/test/ports.py        with Rah connected, on the Mac; ten seconds

The core files UDP that comes in over the virtual network card by the address and port it comes from and keeps a quiet flow
for five to ten minutes. Up to 1.0.1 lookups came from the same address as everything else. One that got a port from an old
flow went where that flow goes and was never answered, however often it was repeated: one site was dead until the next
reconnect. Now lookups have an address of their own.

It sends one packet to a private address, which Rah lets out directly, and then asks for a name from the same port."""
import random, re, socket, struct, subprocess, sys, time

text = subprocess.run(["scutil", "--dns"], capture_output=True, text=True).stdout
server = re.search(r"nameserver\[0\] : (\S+)", text).group(1)
if "172.19.0" not in subprocess.run(["netstat", "-rn", "-f", "inet"], capture_output=True, text=True).stdout:
    sys.exit("Rah is not connected.")


def question(name):
    q = b"".join(bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\0"
    return struct.pack(">6H", random.randrange(1, 65536), 0x0100, 1, 0, 0, 0) + q + struct.pack(">2H", 1, 1)


def ask(used_before, secs=8):
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind(("", 0))
    s.settimeout(1)
    if used_before:
        s.sendto(b"not a question", ("10.64.0.9", 9))
        time.sleep(.5)
    start, tries = time.time(), 0
    while time.time() - start < secs:
        s.sendto(question("www.wikipedia.org"), (server, 53))
        tries += 1
        try:
            if s.recvfrom(1500)[1][0] == server:
                return f"answered after {time.time() - start:.2f} s"
        except socket.timeout:
            pass
    return f"NO ANSWER in {secs} s, asked {tries} times"


def side(to):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.connect(to)  # sends nothing, only picks the way
        return s.getsockname()[0]


print(f"name server in use: {server}, asked from {side((server, 53))}; other traffic leaves from {side(('142.250.1.1', 443))}")
print("from a fresh port:                 ", ask(False))
again = ask(True)
print("from a port with an old UDP flow:  ", again)
sys.exit("NO ANSWER" in again)
