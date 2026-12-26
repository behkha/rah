#!/usr/bin/env python3
"""Does UDP go the right way when it leaves from a port that another program used a moment ago?

  python3 build/test/ports.py        with Rah connected, on the Mac; ten seconds

The core files UDP that comes in over the virtual network card by the address and port it comes from and keeps a quiet flow
for five to ten minutes. Up to 1.0.1 lookups came from the same address as everything else. One that got a port from an old
flow went where that flow goes and was never answered, however often it was repeated: one site was dead until the next
reconnect. Now lookups have an address of their own. Up to 1.0.2 all other UDP still took the way of the old flow: a call that
belongs into the tunnel left past it.

It sends one packet to a private address, which Rah lets out directly. Then it asks for a name from the same port, and a STUN
server from which address it sees this computer. That must be the one it sees from a fresh port."""
import random, re, socket, struct, subprocess, sys, time

text = subprocess.run(["scutil", "--dns"], capture_output=True, text=True).stdout
server = re.search(r"nameserver\[0\] : (\S+)", text).group(1)
if "172.19.0" not in subprocess.run(["netstat", "-rn", "-f", "inet"], capture_output=True, text=True).stdout:
    sys.exit("Rah is not connected.")


def question(name):
    q = b"".join(bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\0"
    return struct.pack(">6H", random.randrange(1, 65536), 0x0100, 1, 0, 0, 0) + q + struct.pack(">2H", 1, 1)


def port(used_before):
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind(("", 0))
    s.settimeout(1)
    if used_before:
        s.sendto(b"not a question", ("10.64.0.9", 9))
        time.sleep(.5)
    return s


def ask(used_before, secs=8):
    s = port(used_before)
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


def seen(used_before):
    s = port(used_before)
    for _ in range(4):
        s.sendto(struct.pack(">HHI12x", 1, 0, 0x2112A442), ("stun.l.google.com", 19302))
        try:
            address = re.search(rb"\0\x20\0\x08\0\x01..(....)", s.recv(1500), re.S)
            if address:
                return address[1]  # scrambled, but always in the same way
        except OSError:  # no answer, or not even the name's
            pass


def side(to):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.connect(to)  # sends nothing, only picks the way
        return s.getsockname()[0]


print(f"name server in use: {server}, asked from {side((server, 53))}; other traffic leaves from {side(('142.250.1.1', 443))}")
print("from a fresh port:                 ", ask(False))
again = ask(True)
print("from a port with an old UDP flow:  ", again)
fresh, old = seen(False), seen(True)
print("other UDP from such a port:        ", "goes the way it goes from a fresh one" if fresh and old == fresh else "GOES ANOTHER WAY than from a fresh one" if fresh else "no STUN server answers here")
sys.exit("NO ANSWER" in again or bool(fresh) and old != fresh)
