"""Exercise two management agents and an independent recipient on a loopback DHT."""

import http.client
import http.server
import json
import socket
import subprocess
import tempfile
import threading
from pathlib import Path
from sessions import ROOT, port, wait_for


def test(folder):
    bootstrap = port(socket.SOCK_DGRAM)
    processes = []
    host, controller, recipient = [
        folder / name for name in ("host", "controller", "recipient")
    ]
    for state in (host, controller, recipient):
        state.mkdir(mode=0o700)
        (state / "config.toml").write_text(
            f'[dht]\nbootstrap=["127.0.0.1:{bootstrap}"]\n'
        )

    def start(state, *args):
        with open(folder / (state.name + ".log"), "a") as log:
            p = subprocess.Popen(args, stdout=log, stderr=log)
        processes.append(p)
        return p

    def cli(state, *args, data=None, fail=False):
        r = subprocess.run(
            [ROOT / "bin/peerway", "--state", state, *args],
            input=data,
            capture_output=True,
            timeout=60,
        )
        assert (r.returncode != 0) == fail, r.stderr.decode()
        return r.stdout.strip()

    def status(state):
        return subprocess.run(
            [ROOT / "bin/peerway", "--state", state, "status"],
            capture_output=True,
            timeout=6,
        ).stdout

    def daemon(state):
        p = start(state, ROOT / "bin/peerwayd", "--state", state, "--local")
        wait_for(lambda: b"online=true" in status(state), "daemon startup")
        return p

    def remote(op, fail=False, **kw):
        info = json.loads((controller / "runtime.json").read_text())
        conn = http.client.HTTPConnection("127.0.0.1", info["port"], timeout=55)
        conn.request(
            "POST",
            f"/v1/remote/{pair}/{op}",
            json.dumps(kw),
            {
                "Content-Type": "application/json",
                "Authorization": "Bearer " + info["token"],
            },
        )
        res = conn.getresponse()
        result = json.loads(res.read())
        conn.close()
        assert (res.status != 200) == fail, result.get("error")
        return result.get("output", "")

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_HEAD(self):
            self.send_response(200)
            self.end_headers()

        def do_GET(self):
            self.do_HEAD()
            self.wfile.write(b"independent recipient")

    server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
    target = f"http://127.0.0.1:{server.server_port}"
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        start(
            folder / "bootstrap",
            "node",
            "-e",
            f'require("hyperdht").bootstrapper({bootstrap},"127.0.0.1",'
            + '{host:"127.0.0.1"}).ready().then(()=>console.log("ready"))',
        )
        wait_for(lambda: "ready" in (folder / "bootstrap.log").read_text(), "bootstrap")
        h, c, r = map(daemon, (host, controller, recipient))
        invite = cli(host, "admin", "invite", "--host", "HomeServer", "--label", "Laptop")
        assert invite.startswith(b"peerway://admin#")
        wait_for(lambda: b"enrolling" in status(host), "admin invitation")
        cli(controller, "join", "--route", "wrong", data=invite, fail=True)
        pair = cli(controller, "admin", "pair", data=invite).decode()
        assert pair.startswith("admin-")
        cli(controller, "admin", "pair", data=invite, fail=True)
        assert not cli(controller, "share", "list") and not cli(host, "share", "list")
        wait_for(
            lambda: b"announced" in status(host) and b"ready" in status(controller),
            "controller startup",
        )
        assert not json.loads(remote("host/list"))["Services"]
        assert json.loads(remote("host/list"))["MappingLimit"] == 384
        remote("host/mapping-limit", mappingLimit=1024, fail=True)
        remote("host/mapping-limit", mappingLimit=256)
        assert b"Host NAT socket limit 256" in cli(host, "diagnostics")
        remote("host/mapping-limit", mappingLimit=512)
        assert json.loads(remote("host/list"))["MappingLimit"] == 512
        remote("admin/invite", fail=True)
        remote("service/add", name="Invalid", target="192.168.1.1:80", fail=True)
        remote("host/test", name="Unsaved", target=target, fail=True)
        remote("service/add", name="Demo", target=target)
        remote("host/update", name="Demo", target=target, replacement="127.0.0.1:12345")
        remote("host/update", name="Demo", target="127.0.0.1:12345", replacement=target)
        remote("host/test", name="Demo", target=target + "/", fail=True)
        assert "200" in remote("host/test", name="Demo", target=target)
        print("PASS Noise-only pairing, isolation and remote service test", flush=True)
        for p in (h, c):
            p.terminate()
            p.wait(timeout=12)
        h, c = map(daemon, (host, controller))
        wait_for(
            lambda: b"announced" in status(host) and b"ready" in status(controller),
            "restored controllers",
        )
        assert json.loads(remote("host/list"))["Services"][0]["Name"] == "Demo"

        assert b"Host NAT socket limit 512" in cli(host, "diagnostics")
        print("PASS controller socket limits, live update and restart", flush=True)

        def issue(name):
            return remote(
                "invite/create",
                name="Demo",
                id=name,
                target=target,
                host="HomeServer",
                label="Browser",
            ).encode()

        issue("share-cancel")
        remote("invite/cancel", id="share-cancel")
        link = issue("share-demo")
        remote(
            "host/update",
            name="Demo",
            target=target,
            replacement="127.0.0.1:12345",
            fail=True,
        )
        cli(recipient, "admin", "pair", data=link, fail=True)
        wait_for(lambda: b"@share-demo enrolling" in status(host), "service invitation")
        url = cli(recipient, "join", "--route", "demo", data=link).decode()
        wait_for(
            lambda: b"demo listening" in status(recipient)
            and b"share-demo announced" in status(host),
            "enrollment",
        )
        c.terminate()
        c.wait(timeout=12)
        body = subprocess.check_output(
            ["curl", "--noproxy", "*", "-fsS", "--max-time", "15", url]
        )
        assert body == b"independent recipient"
        c = daemon(controller)
        wait_for(lambda: b"ready" in status(controller), "controller restored")
        remote("host/revoke", id="share-demo")
        remote("host/delete", name="Demo", target=target)
        assert not json.loads(remote("host/list"))["Services"]
        cli(host, "admin", "revoke", pair)
        assert b"revoked" in cli(host, "admin", "list")
        remote("host/list", fail=True)
        remote("host/mapping-limit", mappingLimit=256, fail=True)
        cli(controller, "admin", "forget", pair)
        for path in folder.glob("*.log"):
            assert all(secret not in path.read_bytes() for secret in (invite, link))
        print(
            "PASS restart, cancellation, offline controller, live revocation and removal",
            flush=True,
        )
    finally:
        for p in reversed(processes):
            if p.poll() is None:
                p.terminate()
                p.wait(timeout=12)
        server.shutdown()
        server.server_close()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as path:
        test(Path(path))
