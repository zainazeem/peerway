"""Run on a Linux Docker host. Only dedicated, internal lab networks are used."""

import argparse
import json
import math
import secrets
import signal
import statistics
import subprocess
import sys
import time
from collections import Counter
from datetime import datetime
from pathlib import Path

HERE = Path(__file__).resolve().parent


def docker(*args, data=None, timeout=60):
    # No credentials in arguments. Even error reporting omits stdin/stdout.
    p = subprocess.run(
        ["docker", *args],
        input=data,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        timeout=timeout,
    )
    if p.returncode:
        raise RuntimeError(p.stderr.decode().strip() or "Docker command failed")
    return p.stdout.decode().strip()


def wait(fn, description, seconds=25):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if fn():
            return
        time.sleep(0.25)
    raise RuntimeError("timeout waiting for " + description)


class Lab:
    def __init__(self, image, slot, limit):
        self.wan = f"198.18.{212 + slot}."
        self.host = f"10.244.{212 + slot}."
        self.client = f"10.245.{212 + slot}."
        self.seeds = [self.wan + str(i) for i in range(50, 62)]
        self.limit = limit
        self.image = image
        self.prefix = "pwlab-" + secrets.token_hex(5) + "-"
        self.nodes = {}
        self.networks = {}
        # Alternate between the two addresses on the same private interface.
        self.source = 10
        self.last_random = None

    def close(self):
        errors = []
        for cmd, items in [
            (["rm", "-f"], self.nodes),
            (["network", "rm"], self.networks),
        ]:
            if items:
                try:
                    docker(*cmd, *items.values())
                except Exception as err:
                    errors.append(str(err))
        if errors:
            raise RuntimeError(f"cleanup failed for {self.prefix}: {errors}")

    def network(self, name, subnet):
        self.networks[name] = docker(
            "network",
            "create",
            "--internal",
            "--subnet",
            subnet + "0/24",
            "--opt",
            "com.docker.network.bridge.gateway_mode_ipv4=isolated",
            self.prefix + name,
        )

    def node(self, name, network, ip, router=False):
        opts = ["--sysctl", "net.ipv4.ip_forward=1"] if router else []
        if name == "host" and self.limit != 384:
            opts.extend(["--env", f"PEERWAY_NAT_GROWTH={self.limit}"])
        self.nodes[name] = docker(
            "run",
            "-d",
            "--name",
            self.prefix + name,
            "--network",
            self.networks[network],
            "--ip",
            ip,
            "--cap-drop=ALL",
            "--cap-add=NET_ADMIN",
            "--read-only",
            "--security-opt=no-new-privileges",
            "--tmpfs",
            "/tmp:rw,nosuid,nodev",
            *opts,
            self.image,
        )

    def run(self, name, *args, user=False, detach=False, data=None, timeout=60):
        opts = ["-i"] if data is not None else []
        if user:
            opts.extend(["-u", "1000:1000"])
        if detach:
            opts.append("-d")
        return docker(
            "exec", *opts, self.nodes[name], *args, data=data, timeout=timeout
        )

    def cli(self, role, *args, data=None):
        return self.run(role, "peerway", *args, user=True, data=data)

    def status(self, role):
        try:
            return self.cli(role, "status")
        except RuntimeError:
            return ""

    def log(self, role):
        return self.run(role, "cat", "/tmp/agent.log", user=True)

    def setup(self):
        for name, subnet in [
            ("wan", self.wan),
            ("host", self.host),
            ("client", self.client),
        ]:
            self.network(name, subnet)
        self.node("dht", "wan", self.seeds[0])
        for ip in self.seeds[1:]:
            self.run("dht", "ip", "addr", "add", ip + "/32", "dev", "eth0")
        self.run(
            "dht",
            "sh",
            "-ec",
            "cat >/tmp/seeds.mjs",
            user=True,
            data=(
                "import DHT from '/opt/peerway/lib/peerway/node_modules/hyperdht/index.js'\n"
                f"const ips = {json.dumps(self.seeds)}\n"
                "const nodes = []\n"
                "for (const host of ips) {\n"
                " const bootstrap = nodes.length ? [ips[0] + ':49737'] : []\n"
                " const n = DHT.bootstrapper(49737, host, {host, bootstrap})\n"
                " nodes.push(n)\n"
                " await n.ready()\n"
                "}\nconsole.log('ready')\n"
            ).encode(),
        )
        self.run(
            "dht",
            "sh",
            "-ec",
            "exec node_modules/bare-runtime-linux-x64/bin/bare /tmp/seeds.mjs >/tmp/agent.log 2>&1",
            user=True,
            detach=True,
        )
        for side, subnet, public in [
            ("host", self.host, 20),
            ("client", self.client, 30),
        ]:
            gw = side + "gw"
            self.node(gw, side, subnet + "2", router=True)
            docker(
                "network",
                "connect",
                "--ip",
                self.wan + str(public),
                self.networks["wan"],
                self.nodes[gw],
            )
            links = json.loads(self.run(gw, "ip", "-j", "-4", "addr"))
            ext = next(
                link["ifname"]
                for link in links
                if any(a["local"].startswith(self.wan) for a in link["addr_info"])
            )
            if side == "host":
                self.host_ext = ext
            if side == "client":
                self.ext = ext
                self.inside = next(
                    link["ifname"]
                    for link in links
                    if any(
                        a["local"].startswith(self.client) for a in link["addr_info"]
                    )
                )
                self.run(gw, "ip", "addr", "add", self.wan + "31/32", "dev", ext)
            rules = f"""
table ip lab {{
 chain observe {{
  type filter hook postrouting priority 110; policy accept;
  ip saddr {self.wan}30 ip daddr {self.wan}20 udp dport 1-65535 counter
  ip saddr {self.wan}31 ip daddr {self.wan}20 udp dport 1-65535 counter
 }}
 chain inbound {{ type filter hook input priority filter; policy drop; }}
 chain guard {{
  type filter hook forward priority filter; policy drop;
  ct state established,related accept
  ip saddr {subnet}0/24 ip daddr {self.wan}0/24 udp dport 1-65535 accept
 }}
 chain nat {{
  type nat hook postrouting priority srcnat; policy accept;
  ip saddr {subnet}10 oifname "{ext}" snat to {self.wan}{public}
  ip saddr {subnet}11 oifname "{ext}" snat to {self.wan}{public + 1}
 }}
}}
"""
            self.run(gw, "nft", "-f", "-", data=rules.encode())
            self.node(side, side, subnet + "10")
            if side == "client":
                self.run(
                    side, "ip", "addr", "add", self.client + "11/24", "dev", "eth0"
                )
            self.run(
                side,
                "ip",
                "route",
                "add",
                "default",
                "via",
                subnet + "2",
                "src",
                subnet + "10",
            )
        wait(lambda: "ready" in self.log("dht"), "DHT")
        for side in ["host", "client"]:
            config = (
                '[network]\nstun=["'
                + self.seeds[0]
                + ':3478","'
                + self.seeds[1]
                + ':3478"]\n'
            )
            self.run(
                side,
                "sh",
                "-ec",
                "mkdir -m 700 /tmp/state; cat >/tmp/state/config.toml",
                data=config.encode(),
                user=True,
            )
            self.run(
                side,
                "sh",
                "-ec",
                'exec peerwayd --dht-bootstrap "$1" >/tmp/agent.log 2>&1',
                "sh",
                ",".join(ip + ":49737" for ip in self.seeds),
                user=True,
                detach=True,
            )
        for side in ["host", "client"]:
            wait(lambda: "online=true" in self.status(side), side + " daemon")
            print(side, self.status(side).splitlines()[0], file=sys.stderr)

    def pair(self):
        self.run(
            "host",
            "sh",
            "-ec",
            "mkdir /tmp/www; echo peerway-lab >/tmp/www/index.html; "
            "exec python -m http.server 8080 -b 127.0.0.1 -d /tmp/www >/tmp/web.log 2>&1",
            user=True,
            detach=True,
        )
        self.cli("host", "service", "add", "--name", "Echo", "--tcp", "echo")
        self.cli(
            "host", "service", "add", "--name", "Web", "--http", "http://127.0.0.1:8080"
        )
        for route, service in [("tcp", "Echo"), ("web", "Web")]:
            link = self.cli("host", "invite", service, "--route", route)
            wait(
                lambda: "@" + route + " enrolling" in self.status("host"),
                route + " enrollment",
            )
            args = ["--listen", "127.0.0.1:0"] if route == "tcp" else []
            self.cli("client", "join", "--route", route, *args, data=link.encode())
            wait(
                lambda: route + " announced" in self.status("host"),
                route + " announced",
            )
            print("paired", route, file=sys.stderr)

    def sent(self):
        chain = json.loads(
            self.run("clientgw", "nft", "-j", "list", "chain", "ip", "lab", "observe")
        )
        counts = [
            expr["counter"]["bytes"]
            for item in chain["nftables"]
            if "rule" in item
            for expr in item["rule"]["expr"]
            if "counter" in expr
        ]
        return counts[self.source - 10]

    def check(self):
        before = self.sent()
        result = json.loads(
            self.run(
                "client",
                "python",
                "-",
                user=True,
                data=(HERE / "check.py").read_bytes(),
            )
        )
        if self.sent() - before < 16384:
            raise RuntimeError("TCP payload did not cross expected translated path")
        return result

    def shape(self, delay, loss):
        for device in [self.ext, self.inside]:
            self.run(
                "clientgw",
                "tc",
                "qdisc",
                "replace",
                "dev",
                device,
                "root",
                "netem",
                "delay",
                f"{delay}ms",
                "loss",
                f"{loss}%",
            )

    def handoff(self, profile, timeout):
        if self.last_random is not None:
            # Measure a fresh handoff outside HyperDHT's randomized cooldown.
            time.sleep(max(0, self.last_random + 21 - time.monotonic()))
            self.last_random = None
        delay, loss = PROFILES[profile]
        self.shape(delay, loss)
        flags = " fully-random" if profile == "random" else ""
        self.run(
            "hostgw",
            "nft",
            "-f",
            "-",
            data=(
                f'flush chain ip lab nat\nadd rule ip lab nat ip saddr {self.host}10 oifname "{self.host_ext}" snat to {self.wan}20{flags}\n'
            ).encode(),
        )
        host_offset = len(self.log("host"))
        offset = len(self.log("client"))
        deadline = time.monotonic() + timeout
        self.source = 21 - self.source
        self.run(
            "client",
            "ip",
            "route",
            "replace",
            "default",
            "via",
            self.client + "2",
            "src",
            self.client + str(self.source),
        )
        if profile == "outage":
            time.sleep(2)
            self.shape(0, 0)

        def events():
            start = None
            connected = {}
            retries = 0
            timings = []
            for line in self.log("client")[offset:].splitlines():
                if not line.startswith("{"):
                    continue
                entry = json.loads(line)
                if entry["msg"] == "IPv4 route changed":
                    start = datetime.fromisoformat(entry["time"])
                if not start:
                    continue
                if entry["msg"] == "control timing":
                    timings.append(entry)
                if entry["msg"] == "route state":
                    if entry["state"] == "connected":
                        connected[entry["route"]] = round(
                            1000
                            * (
                                datetime.fromisoformat(entry["time"]) - start
                            ).total_seconds()
                        )
                    if entry["state"] == "disconnected":
                        retries += 1
                        connected.pop(entry["route"], None)
            if set(connected) == {"web", "tcp"}:
                result.update(
                    first_ms=min(connected.values()),
                    recovery_ms=max(connected.values()),
                    retries=retries,
                    reused=sum(t["reused"] for t in timings),
                    dials=[
                        {
                            k: t[k]
                            for k in (
                                "lookup_ms",
                                "negotiation_ms",
                                "direct_ms",
                                "local_random",
                                "remote_random",
                            )
                        }
                        for t in timings
                        if not t["reused"]
                    ],
                )
                return True
            return False

        result = {"profile": profile}
        wait(events, "automatic route recovery", deadline - time.monotonic())
        result.update(self.check())
        if profile == "random":
            self.last_random = time.monotonic()
            paths = [
                json.loads(line)
                for line in self.log("host")[host_offset:].splitlines()
                if '"host path timing"' in line
            ]
            if not any(t["remote_random"] for t in result["dials"]) or not any(
                t["local_random"] for t in paths
            ):
                raise RuntimeError("random NAT not confirmed by both peers")
            result["host"] = [
                {
                    k: t.get(k)
                    for k in (
                        "setup_ms",
                        "analysis_ms",
                        "direct_ms",
                        "early_random",
                        "early_refresh",
                        "mapping_sockets",
                    )
                }
                for t in paths
            ]
            counts = [
                t["mapping_sockets"] for t in result["host"] if t.get("mapping_sockets")
            ]
            if not counts or min(counts) < 256 or max(counts) > self.limit:
                raise RuntimeError("missing or out-of-range host mapping socket count")
            result["sockets_at_connect"] = max(counts)
        return result


PROFILES = {
    "baseline": (0, 0),
    "latency": (30, 0),
    "loss": (30, 1),
    "outage": (0, 100),
    "random": (25, 0),
}


def summary(rows):
    ok = [r for r in rows if "failure" not in r]
    stats = dict(
        trials=len(rows),
        passed=len(ok),
        within_5s=sum(r["recovery_ms"] <= 5000 for r in ok),
        failures=dict(Counter(r["failure"] for r in rows if "failure" in r)),
    )
    if ok:
        for field in ["recovery_ms", "first_ms", "tcp_ms", "http_ms"]:
            values = sorted(r[field] for r in ok)
            stats[field] = dict(
                median=statistics.median(values),
                p95=values[math.ceil(0.95 * len(values)) - 1],
            )
        stats["retries"] = sum(r["retries"] for r in ok)
    return stats


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("image")
    parser.add_argument("--trials", type=int, default=3)
    parser.add_argument(
        "--profiles", nargs="+", choices=PROFILES, default=list(PROFILES)
    )
    parser.add_argument("--timeout", type=int, default=60)
    parser.add_argument("--slot", type=int, choices=range(12), default=0)
    limits = parser.add_mutually_exclusive_group()
    limits.add_argument("--growth", dest="limit", action="store_const", const=512)
    limits.add_argument("--limit", type=int, choices=(256, 384, 512))
    parser.set_defaults(limit=384)
    opts = parser.parse_args()
    if opts.trials < 1 or opts.timeout < 1:
        parser.error("positive trial count and timeout required")
    if len(opts.profiles) != len(set(opts.profiles)):
        parser.error("duplicate profile")
    lab = Lab(opts.image, opts.slot, opts.limit)
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    signal.signal(signal.SIGHUP, lambda *_: sys.exit(129))
    try:
        lab.setup()
        lab.pair()
        print(
            json.dumps(
                {
                    "initial": lab.check(),
                    "build": lab.status("client").split()[1],
                    "slot": opts.slot,
                    "growth": opts.limit > 256,
                    "limit": opts.limit,
                }
            ),
            flush=True,
        )
        failed = False
        for profile in opts.profiles:
            rows = []
            for i in range(opts.trials):
                try:
                    row = lab.handoff(profile, opts.timeout)
                except (RuntimeError, subprocess.TimeoutExpired) as err:
                    failed = True
                    reason = (
                        "timeout"
                        if isinstance(err, subprocess.TimeoutExpired)
                        or str(err).startswith("timeout")
                        else "check"
                    )
                    row = dict(profile=profile, failure=reason)
                    print(profile, str(err)[-450:], file=sys.stderr)
                    lab.shape(0, 0)
                    if profile == "random":
                        lab.last_random = time.monotonic()
                row["trial"] = i + 1
                rows.append(row)
                print(json.dumps(row), flush=True)
            print(
                json.dumps({"profile": profile, "summary": summary(rows)}), flush=True
            )
        if failed:
            sys.exit(1)
    finally:
        lab.close()


if __name__ == "__main__":
    main()
