"""Run the headless daemons and CLI from outside the source checkout."""
import http.client
import json
import os
import signal
import socket
import subprocess
import tempfile
from pathlib import Path
from sessions import ROOT, port, probe, wait_for, check_closed


def test(folder):
    processes = []
    bootstrap = port(socket.SOCK_DGRAM)
    for role in ("host", "client"):
        state = folder / role
        state.mkdir(mode=0o700)
        (state / "config.toml").write_text(
            f'[dht]\nbootstrap=["127.0.0.1:{bootstrap}"]\n[session]\nidle="1m"\n'
        )

    def cli(role, *args, data=None, fail=False):
        result = subprocess.run([ROOT / "bin/peerway", "--state", folder / role, *args],
                                input=data, capture_output=True, timeout=60, cwd=folder)
        if fail:
            assert result.returncode != 0
        elif result.returncode:
            raise AssertionError(result.stderr.decode())
        return result.stdout.strip()

    def runtime(role):
        return json.loads((folder / role / "runtime.json").read_text())

    def start(role):
        with (folder / (role + ".log")).open("a") as log:
            p = subprocess.Popen([ROOT / "bin/peerwayd", "--state", folder / role, "--local"],
                                 cwd=folder, stdout=log, stderr=log)
        processes.append(p)
        wait_for(lambda: (folder / role / "runtime.json").exists(), "runtime missing")
        def ready():
            result = subprocess.run([ROOT / "bin/peerway", "--state", folder / role, "status"],
                                    cwd=folder, capture_output=True, timeout=5)
            return result.returncode == 0 and b"DHT online=true" in result.stdout
        wait_for(ready, "daemon not ready")
        return p

    def has(role, marker):
        return marker in cli(role, "status")

    def auth(info, token, origin=None):
        h = http.client.HTTPConnection("127.0.0.1", info["port"], timeout=3)
        headers = {"Content-Type": "application/json"}
        if origin is not None:
            headers["Origin"] = origin
        if token:
            headers["Authorization"] = "Bearer " + token
        h.request("POST", "/v1/status", "{}", headers)
        response = h.getresponse()
        response.read()
        h.close()
        return response.status

    def recipient(action, route=None):
        info = runtime("client")
        h = http.client.HTTPConnection("127.0.0.1", info["port"], timeout=12)
        headers = {"Content-Type": "application/json", "Authorization": "Bearer " + info["token"]}
        body = {"id": route} if route else {}
        h.request("POST", "/v1/client/" + action, json.dumps(body), headers)
        response = h.getresponse()
        result = json.loads(response.read())
        h.close()
        assert response.status == 200, result.get("error")
        return result.get("output")

    def stop(p):
        p.terminate()
        p.wait(timeout=12)
        assert p.returncode == 0

    try:
        with (folder / "bootstrap.log").open("a") as log:
            processes.append(subprocess.Popen(["node", "-e",
                f'require("hyperdht").bootstrapper({bootstrap},"127.0.0.1",'
                '{host:"127.0.0.1"}).ready().then(()=>console.log("ready"))'],
                stdout=log, stderr=log))
        wait_for(lambda: "ready" in (folder / "bootstrap.log").read_text(), "bootstrap")
        cli("host", "status", fail=True)
        host, client = start("host"), start("client")
        info = runtime("host")
        assert not (folder / "host/join.sock").exists()
        assert (folder / "host/runtime.json").stat().st_mode & 0o777 == 0o600
        assert auth(info, None) == 401
        assert auth(info, info["token"], "") == 403
        assert auth(info, info["token"], "https://example.com") == 403
        assert auth(info, info["token"]) == 200
        assert b"idle 1m0s" in cli("host", "diagnostics")
        print("PASS runtime access, authentication and Origin checks", flush=True)

        cli("host", "service", "add", "--name", "Demo", "--tcp", "echo")
        cli("host", "service", "add", "--name", "Photos", "--http", "http://127.0.0.1:2283")
        assert b"Photos" in cli("host", "service", "list")
        cli("host", "invite", "Photos", "--route", "unused")
        cli("host", "invite", "cancel", "unused")
        assert b"unused canceled" in cli("host", "invite", "list")
        link = cli("host", "invite", "Demo", "--route", "test", "--label", "Recipient")
        assert link.startswith(b"peerway://join#")
        wait_for(lambda: has("host", b"@test enrolling"), "invite")
        address = cli("client", "join", "--route", "remote", "--listen", "127.0.0.1:0", data=link)
        assert cli("client", "endpoint", "remote") == address
        wait_for(lambda: has("client", b"remote listening"), "listener")
        wait_for(lambda: has("host", b"test announced"), "route")
        original = cli("host", "share", "list")
        print("PASS authenticated CLI enrollment and cancellation", flush=True)
        stop(host)
        assert not (folder / "host/runtime.json").exists()
        host = start("host")
        fresh = runtime("host")
        assert fresh["token"] != info["token"] and auth(fresh, info["token"]) == 401
        assert original == cli("host", "share", "list")
        wait_for(lambda: has("host", b"test announced"), "persistent route")
        pid = int(subprocess.check_output(["pgrep", "-P", str(host.pid)]))
        os.kill(pid, signal.SIGKILL)
        wait_for(lambda: (folder / "host.log").read_text().count('"route":"test","state":"announced"') >= 3,
                 "sidecar recovery")
        assert has("host", b"test announced")
        library = json.loads(recipient("library"))
        assert len(library["Shares"]) == 1
        share = library["Shares"][0]
        assert share["Name"] == "Demo" and share["Endpoint"] == address.decode()
        assert share["Phase"] == "listening" and not share["HTTP"]
        recipient("connect", "remote")
        wait_for(lambda: has("client", b"remote connected"), "warm session")
        assert json.loads(recipient("library"))["Shares"][0]["Path"] == "Loopback"
        with socket.create_connection(("127.0.0.1", int(address.split(b":")[1])), timeout=30) as conn:
            probe(conn)
            cli("host", "share", "revoke", "test")
            check_closed(conn)
        assert b"revoked" in cli("host", "share", "list")
        recipient("remove", "remote")
        assert json.loads(recipient("library"))["Shares"] == []
        print("PASS recipient library, preconnection and local removal", flush=True)
        photos = cli("host", "invite", "Photos", "--host", "Home Server", "--route", "web")
        wait_for(lambda: has("host", b"@web enrolling"), "web invite")
        url = cli("client", "join", "--route", "library", data=photos)
        assert url.startswith(b"http://photos-on-home-server-")
        stop(client)
        client = start("client")
        assert cli("client", "url", "library") == url
        assert url in cli("client", "share", "list")
        assert json.loads(recipient("library"))["Shares"][0]["Endpoint"] == url.decode()
        print("PASS bookmark survives restart and matches CLI and desktop", flush=True)
        stop(client)
        stop(host)
        for role in ("client", "host"):
            log = (folder / (role + ".log")).read_bytes()
            assert all(s not in log for s in [link, info["token"].encode(), fresh["token"].encode()])
        print("PASS token rotation, restart, sidecar recovery, TCP and live revocation")
    finally:
        for p in reversed(processes):
            if p.poll() is None:
                p.terminate()
                try:
                    p.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as d:
        test(Path(d))
