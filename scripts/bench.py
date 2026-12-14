"""Measure a known TCP echo share. No application data is logged."""

import argparse
import concurrent.futures
import os
import socket
import statistics
import threading
import time

p = argparse.ArgumentParser()
p.add_argument("endpoint", help="host:port of a dedicated TCP echo service")
p.add_argument("--mib", type=int, default=8, help="total MiB echoed per trial")
p.add_argument("--streams", type=int, default=1)
p.add_argument("--trials", type=int, default=3)
args = p.parse_args()
host, port = args.endpoint.rsplit(":", 1)
host = host.strip("[]")


def connect():
    return socket.create_connection((host, int(port)), timeout=100)


def probe():
    start = time.monotonic()
    with connect() as c:
        c.sendall(b"p")
        if c.recv(1) != b"p":
            raise ValueError("not an echo target")
    return (time.monotonic() - start) * 1000


def run(payload):
    with connect() as c:
        t = threading.Thread(target=c.sendall, args=(payload,))
        t.start()
        data = bytearray(len(payload))
        view = memoryview(data)
        while view:
            n = c.recv_into(view)
            if not n:
                raise ValueError("short echo")
            view = view[n:]
        t.join()
        if data != payload:
            raise ValueError("echo mismatch")


if min(args.mib, args.streams, args.trials) < 1:
    p.error("all counts must be positive")
print("first ms", round(probe(), 2), flush=True)
print(
    "warm median ms", round(statistics.median(probe() for _ in range(7)), 2), flush=True
)
payloads = [os.urandom(args.mib * 1048576 // args.streams) for _ in range(args.streams)]
rates = []
with concurrent.futures.ThreadPoolExecutor(args.streams) as workers:
    for _ in range(args.trials):
        start = time.monotonic()
        list(workers.map(run, payloads))
        rates.append(sum(map(len, payloads)) * 8 / 1e6 / (time.monotonic() - start))
        print("verified Mbps", round(rates[-1], 2), flush=True)
print("median Mbps", round(statistics.median(rates), 2))
