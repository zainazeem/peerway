"""Exercise the CLI, a real OpenSSH client and a binary TCP protocol on loopback."""
import concurrent.futures
import hashlib
import os
import socket
import socketserver
import subprocess
import tempfile
import threading
from pathlib import Path

from sessions import port, wait_for

received = threading.Event()
payload = os.urandom(1024 * 1024 + 137)


class Protocol(socketserver.BaseRequestHandler):
    def handle(self):
        conn = self.request
        conn.settimeout(15)
        conn.sendall(b"ready\n")
        mode = conn.recv(1)
        if mode == b"S":
            conn.sendall(b"done")
            conn.shutdown(socket.SHUT_WR)
        digest = hashlib.sha256()
        while chunk := conn.recv(8192):
            digest.update(chunk)
        if mode == b"S":
            if digest.digest() == hashlib.sha256(payload).digest():
                received.set()
        elif mode == b"C":
            conn.sendall(digest.digest())


def test(folder):
    processes = []
    bootstrap = port(socket.SOCK_DGRAM)

    def spawn(name, *args):
        with (folder / (name + ".log")).open("a") as log:
            p = subprocess.Popen(args, stdout=log, stderr=log)
        processes.append(p)
        return p

    def expect(name, text):
        path = folder / (name + ".log")
        wait_for(lambda: text in path.read_text(), text)

    def cli(role, command, *args, data=None, fail=False):
        p = subprocess.run([f"bin/hybrid-{role}", command, *args, "--state", str(folder / role)],
                           input=data, capture_output=True, timeout=50)
        if fail:
            assert p.returncode != 0, "invalid command accepted"
        else:
            assert p.returncode == 0, p.stderr.decode()
        return p.stdout.strip()

    def enroll(name, target, listen="127.0.0.1:0"):
        cli("host", "service", "add", "--name", name, "--kind", "tcp", "--target", target)
        link = cli("host", "invite", "--route", name, "--service", name)
        expect("host", "Invitation ready " + name)
        join = ("client", "join", "--route", name, "--listen")
        cli(*join, "0.0.0.0:1234", data=link, fail=True)
        cli(*join, f"127.0.0.1:{app.server_address[1]}", data=link, fail=True)
        assert name.encode() + b" pending" in cli("host", "invites")
        cli(*join, listen, data=link)
        expect("host", "DHT route announced " + name)
        expect("client", "Listening " + name)
        endpoint = cli("client", "endpoint", "--route", name).decode()
        host, number = endpoint.split(":")
        assert host == "127.0.0.1" and int(number) > 0 and endpoint != target
        if not listen.endswith(":0"):
            assert listen == endpoint
        return host, int(number)

    def half_close(mode):
        with socket.create_connection(address, timeout=20) as c:
            assert c.recv(6, socket.MSG_WAITALL) == b"ready\n"
            c.sendall(mode)
            if mode == b"S":
                assert c.recv(4, socket.MSG_WAITALL) == b"done"
                assert c.recv(1) == b""
            c.sendall(payload)
            c.shutdown(socket.SHUT_WR)
            if mode == b"C":
                assert c.recv(32, socket.MSG_WAITALL) == hashlib.sha256(payload).digest()
                assert c.recv(1) == b""

    app = socketserver.ThreadingTCPServer(("127.0.0.1", 0), Protocol)
    threading.Thread(target=app.serve_forever, daemon=True).start()
    try:
        spawn("boot", "node", "-e", f'require("hyperdht").bootstrapper({bootstrap},"127.0.0.1",'
              '{host:"127.0.0.1"}).ready().then(()=>console.log("ready"))')
        expect("boot", "ready")
        for role in ("host", "client"):
            spawn(role, f"bin/hybrid-{role}", "agent", "--state", str(folder / role),
                  "--local", "--dht-bootstrap", f"127.0.0.1:{bootstrap}")
        wait_for(lambda: (folder / "client/join.sock").is_socket(), "client startup")
        address = enroll("binary", f"127.0.0.1:{app.server_address[1]}")
        half_close(b"S")
        assert received.wait(5), "server lost the client's last bytes"
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            list(pool.map(half_close, [b"C"] * 4))
        log = (folder / "client.log").read_text()
        assert log.count("Session ready binary") == 1 and "TCP half-close enabled" in log
        print("PASS server greeting, simultaneous binary transfers and both half-close directions", flush=True)
        key = folder / "testkey"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key)], check=True)
        spawn("ssh", "bin/sshfixture", str(key) + ".pub")
        expect("ssh", "ssh-ed25519")
        target, public = (folder / "ssh.log").read_text().strip().split(" ", 1)
        host, number = enroll("ssh", target, f"127.0.0.1:{port()}")
        known = folder / "known"
        known.write_text(f"[{host}]:{number} {public}\n")
        output = subprocess.check_output([
            "ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentityAgent=none",
            "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=yes",
            "-o", f"UserKnownHostsFile={known}", "-p", str(number), "-i", str(key),
            "test@" + host, "peerway-test"], timeout=30)
        assert output == b"SSH through Peerway\n"
        print("PASS OpenSSH client with temporary keys and pinned host identity")
        cli("client", "revoke", "--route", "binary")
        cli("client", "endpoint", "--route", "binary", fail=True)
        with socket.socket() as probe:
            assert probe.connect_ex(address) != 0
        print("PASS listener closed on revocation")
    except BaseException:
        for log in folder.glob("*.log"):
            print(log.name, log.read_text()[-1600:])
        raise
    finally:
        for p in reversed(processes):
            if p.poll() is None:
                p.terminate()
                p.wait(timeout=8)
        app.shutdown()
        app.server_close()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as d:
        test(Path(d))
