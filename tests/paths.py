"""Compare three independent grants, path reuse and one-grant multiplexing."""

import concurrent.futures
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time
from sessions import ROOT, port, wait_for, check_closed


def test(folder):
    processes = []
    bootstrap = port(socket.SOCK_DGRAM)

    def start(role, *args):
        with (folder / (role + ".log")).open("a") as log:
            p = subprocess.Popen(args, stdout=log, stderr=log)
        processes.append(p)
        return p

    def cli(role, *args, data=None):
        return subprocess.run(
            [ROOT / "bin/peerway", "--state", folder / role, *args],
            input=data,
            capture_output=True,
            check=True,
            timeout=45,
        ).stdout.strip()

    def status(role):
        return subprocess.run(
            [ROOT / "bin/peerway", "--state", folder / role, "status"],
            capture_output=True,
            timeout=5,
        ).stdout

    def daemon(role):
        p = start(role, ROOT / "bin/peerwayd", "--state", folder / role, "--local")
        wait_for(lambda: b"online=true" in status(role), "daemon")
        return p

    def logged():
        return (folder / "client.log").read_text()

    def echo(c):
        data = os.urandom(512)
        c.sendall(data)
        assert c.makefile("rb").read(len(data)) == data

    def dial(addr):
        c = socket.create_connection(("127.0.0.1", addr), timeout=15)
        echo(c)
        return c

    def batch(label, addresses):
        with concurrent.futures.ThreadPoolExecutor(3) as pool:
            t = time.monotonic()
            sockets = list(pool.map(dial, addresses))
            print(label, round(1000 * (time.monotonic() - t), 2), "ms", flush=True)
        return sockets

    def retire(sockets):
        for c in sockets:
            c.close()
        wait_for(lambda: status("client").count(b" listening") == 3, "idle retirement")

    try:
        start(
            "bootstrap",
            "node",
            "-e",
            f'require("hyperdht").bootstrapper({bootstrap},"127.0.0.1",'
            + '{host:"127.0.0.1"}).ready().then(()=>console.log("ready"))',
        )
        wait_for(lambda: "ready" in (folder / "bootstrap.log").read_text(), "bootstrap")
        subprocess.run(
            [
                "go",
                "test",
                "-count=1",
                "-run",
                "^TestRoamingDialCleanup$",
                "./internal/agent",
            ],
            env={**os.environ, "PEERWAY_TEST_BOOTSTRAP": f"127.0.0.1:{bootstrap}"},
            check=True,
            timeout=90,
            cwd=ROOT,
        )
        print(
            "PASS interrupted dial keeps path hints, removal discards them", flush=True
        )
        for role in ["host", "client"]:
            state = folder / role
            state.mkdir(mode=0o700)
            (state / "config.toml").write_text(
                f'[dht]\nbootstrap=["127.0.0.1:{bootstrap}"]\n[session]\nidle="1s"\n'
            )
        host = daemon("host")
        daemon("client")
        cli("host", "service", "add", "--name", "Test", "--tcp", "echo")
        ports = []
        for i in range(3):
            name = f"grant{i}"
            link = cli("host", "invite", "Test", "--route", name)
            wait_for(
                lambda: ("@" + name + " enrolling").encode() in status("host"), "invite"
            )
            addr = cli(
                "client", "join", "--route", name, "--listen", "127.0.0.1:0", data=link
            )
            ports.append(int(addr.split(b":")[1]))
        wait_for(
            lambda: status("host").count(b" announced") == 3
            and status("client").count(b" listening") == 3,
            "paired",
        )
        logStart = len(logged())
        retire(batch("Independent", ports))
        assert "reused UDP path" not in logged()[logStart:]
        retire(batch("Single grant multiplexed", [ports[0]] * 3))
        logStart = len(logged())
        sockets = batch("Separate grants on same path", ports)
        lines = [
            line
            for line in logged()[logStart:].splitlines()
            if "reused UDP path" in line
        ]
        assert len(lines) == 2, logged()[logStart:][-1000:]
        leader = next(i for i in range(3) if f"grant{i}" not in str(lines))
        cli("host", "share", "revoke", f"grant{leader}")
        check_closed(sockets[leader])
        keep = [c for i, c in enumerate(sockets) if i != leader]
        for c in keep:
            echo(c)
            c.close()
        print(
            "PASS independent credentials and revocation on a reused UDP path",
            flush=True,
        )
        wait_for(lambda: status("client").count(b" listening") >= 2, "idle retirement")
        host.terminate()
        host.wait(timeout=12)
        daemon("host")
        wait_for(lambda: status("host").count(b" announced") == 2, "restarted listener")
        logStart = len(logged())
        for i, addr in enumerate(ports):
            if i != leader:
                dial(addr).close()
        assert "reused UDP path" not in logged()[logStart:]
        print("PASS stale ticket falls back to new independent handshake", flush=True)
    finally:
        for p in reversed(processes):
            if p.poll() is None:
                p.terminate()
                p.wait(timeout=12)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as path:
        test(Path(path))
