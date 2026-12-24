#!/usr/bin/env python3
"""Shows how an app cuts up its TLS hello: listens on this computer and counts the pieces.

  python3 build/test/hello.py 41001 41002      one port per made-up config, to tell them apart; ends after 15 minutes"""
import socket, sys, threading, time


def look(port, c):
    c.settimeout(1.5)
    got = b""
    try:
        while len(got) < 6000 and (x := c.recv(4096)):
            got += x
    except OSError:
        pass
    c.close()
    sizes, i = [], 0
    while i + 5 <= len(got) and got[i] == 0x16:  # one TLS record after the other
        n = int.from_bytes(got[i + 3:i + 5], "big")
        sizes.append(len(got[i + 5:i + 5 + n]))
        i += 5 + n
    print(time.strftime("%H:%M:%S"), f"port {port}: {len(sizes)} pieces {sizes[:20]}" if sizes else f"port {port}: no TLS hello", flush=True)


def serve(port):
    s = socket.create_server(("127.0.0.1", port))
    while True:
        threading.Thread(target=look, args=(port, s.accept()[0]), daemon=True).start()


for p in map(int, sys.argv[1:]):
    threading.Thread(target=serve, args=(p,), daemon=True).start()
print("listening", flush=True)
time.sleep(900)
