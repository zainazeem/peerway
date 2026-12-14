"""Runs unprivileged in the lab client. No token or capability leaves it."""

import concurrent.futures
import http.client
import json
import os
import socket
import subprocess
import time
import urllib.parse
from pathlib import Path


def cli(*args):
    return subprocess.check_output(["peerway", *args], timeout=5).decode().strip()


def tcp():
    endpoint = cli("endpoint", "tcp")
    data = os.urandom(16384)
    start = time.monotonic()
    with socket.create_connection(
        ("127.0.0.1", int(endpoint.split(":")[-1])), timeout=45
    ) as sock:
        sock.sendall(data)
        with sock.makefile("rb") as incoming:
            if incoming.read(len(data)) != data:
                raise ValueError("TCP echo mismatch")
    return round(1000 * (time.monotonic() - start), 2)


def web():
    url = urllib.parse.urlsplit(cli("url", "web"))
    conn = http.client.HTTPConnection("127.0.0.1", url.port, timeout=45)
    start = time.monotonic()
    conn.request("GET", url.path, headers={"Host": url.netloc})
    response = conn.getresponse()
    if response.status != 200 or response.read() != b"peerway-lab\n":
        raise ValueError("HTTP status or body mismatch")
    conn.close()
    return round(1000 * (time.monotonic() - start), 2)


with concurrent.futures.ThreadPoolExecutor(2) as pool:
    times = list(pool.map(lambda f: f(), [tcp, web]))
info = json.loads(Path("/tmp/state/runtime.json").read_text())
api = http.client.HTTPConnection("127.0.0.1", info["port"], timeout=5)
api.request(
    "POST",
    "/v1/client/library",
    "{}",
    {"Content-Type": "application/json", "Authorization": "Bearer " + info["token"]},
)
shares = json.loads(json.loads(api.getresponse().read())["output"])["Shares"]
if len(shares) != 2 or any(
    s["Path"] != "Public IPv4" or s["Phase"] != "connected" for s in shares
):
    raise RuntimeError("expected two active routed paths")
print(json.dumps(dict(tcp_ms=times[0], http_ms=times[1])))
