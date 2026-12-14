"""Exercise real Go, Bare, SQLite and Hysteria processes on loopback only."""
import os
import signal
import socket
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
os.chdir(ROOT)


def port(kind=socket.SOCK_STREAM):
    with socket.socket(socket.AF_INET, kind) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def wait_for(predicate, message, timeout=30):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if predicate():
            return
        time.sleep(0.1)
    raise AssertionError(message)


def probe(conn):
    payload = os.urandom(4096)
    conn.sendall(payload)
    data = bytearray()
    while len(data) < len(payload):
        part = conn.recv(len(payload) - len(data))
        assert part, "unexpected EOF"
        data.extend(part)
    assert data == payload


def check_closed(conn):
    conn.settimeout(25)
    try:
        assert not conn.recv(1), "route still sending"
    except ConnectionResetError:
        pass
    conn.close()


def test(directory):
    logs = {}
    processes = []
    bootstrap = port(socket.SOCK_DGRAM)
    ports = [port(), port()]

    def spawn(name, *args):
        log = directory / (name + ".log")
        logs[name] = log
        with log.open("a") as f:
            p = subprocess.Popen(args, stdout=f, stderr=f)
        processes.append(p)
        return p

    def cli(role, action, *flags):
        return [str(Path(os.getenv("PEERWAY_TEST_BIN", "bin")) / f"hybrid-{role}"), action, "--state", str(directory / role), *flags]

    def run(role, action, *flags):
        return subprocess.check_output(cli(role, action, *flags), timeout=15, text=True).strip()

    def start(role):
        return spawn(role, *cli(role, "agent", "--local", "--idle", "3s",
                               "--dht-bootstrap", f"127.0.0.1:{bootstrap}"))

    def expect(role, text, count=1, timeout=30):
        wait_for(lambda: logs[role].read_text().count(text) >= count,
                 f"{role} missing {text} x {count}", timeout)

    def connect(i):
        sock = socket.create_connection(("127.0.0.1", ports[i]), timeout=30)
        probe(sock)
        return sock

    try:
        spawn("bootstrap", "node", "-e",
              f'require("hyperdht").bootstrapper({bootstrap},"127.0.0.1",'
              '{host:"127.0.0.1"}).ready().then(()=>console.log("ready"))')
        expect("bootstrap", "ready")
        host, client = start("host"), start("client")
        for i, p in enumerate(ports):
            ck = run("client", "pair", "--route", f"local{i}", "--listen", f"127.0.0.1:{p}")
            hk = run("host", "pair", "--route", f"share{i}", "--target", "echo", "--peer", ck)
            assert run("client", "pair", "--route", f"local{i}", "--peer", hk) == ck
            expect("host", f"DHT route announced share{i}")
            expect("client", f"Listening local{i}")
        before = run("host", "list")
        a, b, c = connect(0), connect(0), connect(1)
        assert logs["client"].read_text().count("Session ready local0") == 1
        print("PASS simultaneous shares and multiplexed streams", flush=True)
        a.close()
        b.close()
        expect("client", "Session idle local0")
        a = connect(0)
        expect("client", "Session ready local0", 2)
        time.sleep(11)
        probe(a)
        probe(c)
        assert logs["client"].read_text().count("Session ready local1") == 1
        print("PASS idle retirement, fresh session and heartbeat", flush=True)
        host.terminate()
        host.wait(timeout=8)
        host = start("host")
        assert run("host", "list") == before
        expect("host", "DHT route announced share0", 2)
        expect("client", "Session ready local0", 3, 50)
        expect("client", "Session ready local1", 2, 50)
        check_closed(a)
        check_closed(c)
        a, c = connect(0), connect(1)
        print("PASS automatic recovery without new client traffic", flush=True)
        run("host", "revoke", "--route", "share0")
        check_closed(a)
        probe(c)
        assert "echo revoked" in run("host", "list")
        print("PASS live revocation isolated to one share", flush=True)
        run("client", "revoke", "--route", "local0")
        c.close()
        client.terminate()
        client.wait(timeout=8)
        client = start("client")
        expect("client", "Listening local1", 2)
        c = connect(1)
        pid = int(subprocess.check_output(["pgrep", "-P", str(host.pid)]))
        os.kill(pid, signal.SIGKILL)
        expect("host", "DHT route announced share1", 3)
        assert logs["host"].read_text().count("DHT route announced share0") == 2
        check_closed(c)
        connect(1).close()
        print("PASS client restart, host sidecar recovery and persistent revocation", flush=True)
    except BaseException:
        for role, path in logs.items():
            print(role, path.read_text()[-2500:])
        raise
    finally:
        for proc in reversed(processes):
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temp:
        test(Path(temp))
