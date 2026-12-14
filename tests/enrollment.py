"""End-to-end enrollment using an isolated DHT and disposable private stores."""
import base64
import json
import socket
import sqlite3
import subprocess
import tempfile
from pathlib import Path
from sessions import port, probe, wait_for


def test(folder):
    procs = []
    bootstrap = port(socket.SOCK_DGRAM)
    addr = f"127.0.0.1:{bootstrap}"
    listener = f"127.0.0.1:{port()}"

    def command(name, action, *args):
        role = "host" if name == "host" else "client"
        return [f"bin/hybrid-{role}", action, "--state", str(folder/name), *args]

    def run(name, action, *args, data=None):
        return subprocess.check_output(command(name, action, *args), input=data, timeout=50)

    def spawn(name, *args):
        with (folder/(name+".log")).open("ab") as log:
            p = subprocess.Popen(args, stdout=log, stderr=log)
        procs.append(p)
        return p

    def wait(name, text, count=1):
        wait_for(lambda: (folder/(name+".log")).read_text().count(text) >= count, text)

    def agent(name):
        return spawn(name, *command(name, "agent", "--local", "--dht-bootstrap", addr))

    def check_data():
        with socket.create_connection(("127.0.0.1", int(listener.split(":")[1])), timeout=20) as c:
            probe(c)

    try:
        spawn("bootstrap", "node", "-e",
              f'require("hyperdht").bootstrapper({bootstrap},"127.0.0.1",'
              '{host:"127.0.0.1"}).ready().then(()=>console.log("ready"))')
        wait("bootstrap","ready")
        qr = folder/"invite.png"
        uri = run("host","invite","--route","laptop","--target","echo","--service","Demo",
                  "--label","private","--qr",str(qr))
        assert qr.read_bytes()[:8] == b"\x89PNG\r\n\x1a\n" and not qr.stat().st_mode & 0o077
        assert uri.startswith(b"peerway://join#")
        payload = json.loads(base64.urlsafe_b64decode(uri.strip().split(b"#")[1]+b"==="))
        assert set(payload)=={"version","host","service","kind","capability","enrollmentPublicKey","expiresAt"}
        assert b"Demo" in run("client","inspect",data=uri)
        host = agent("host")
        wait("host","Invitation ready laptop")
        host.terminate()
        host.wait(timeout=8)
        host = agent("host")
        wait("host","Invitation ready laptop",2)
        client = agent("client")
        wait_for(lambda: (folder/"client"/"join.sock").exists(),"client agent unavailable")
        args = ["--route","demo","--listen",listener]
        forged = dict(payload,capability="A"*43)
        bad = b"peerway://join#"+base64.urlsafe_b64encode(json.dumps(forged).encode()).rstrip(b"=")
        result = subprocess.run(command("client","join",*args),input=bad,capture_output=True,timeout=45)
        assert result.returncode != 0 and b"pending" in run("host","invites")
        assert b"Paired" in run("client","join",*args,data=uri)
        wait("host","Closed route @laptop")
        wait("host","DHT route announced laptop")
        wait("client","Listening demo")
        check_data()
        with sqlite3.connect(folder/"host"/"routes.db") as db:
            assert db.execute("SELECT status,seed FROM invites").fetchone()==("used",None)
            hk,peer = db.execute("SELECT public,peer FROM routes").fetchone()
            assert hk!=payload["enrollmentPublicKey"]
        with sqlite3.connect(folder/"client"/"routes.db") as db:
            assert db.execute("SELECT public,peer FROM routes").fetchone()==(peer,hk)
        print("PASS live enrollment with Noise key binding and echo",flush=True)
        for p in [host,client]:
            p.terminate()
            p.wait(timeout=8)
        agent("host")
        agent("client")
        wait("host","DHT route announced laptop",2)
        wait("client","Listening demo",2)
        check_data()
        assert (folder/"host.log").read_text().count("Invitation ready laptop")==2
        for f in folder.rglob("*"):
            if f.suffix in (".log",".db"):
                assert payload["capability"].encode() not in f.read_bytes()
        print("PASS durable pairing, no restored used invite or logged capability",flush=True)
        for name,ttl in [("short","2s"),("cancelme","1h")]:
            run("host","invite","--route",name,"--target","echo","--expires",ttl)
            wait("host","Invitation ready "+name)
            if name=="cancelme":
                run("host","cancel","--route",name)
            wait("host","Closed route @"+name)
        statuses = run("host","invites")
        assert b"short expired" in statuses and b"cancelme canceled" in statuses
        print("PASS expiry and cancellation close temporary routes")
    finally:
        for p in reversed(procs):
            if p.poll() is None:
                p.terminate()
                p.wait(timeout=8)


if __name__=="__main__":
    with tempfile.TemporaryDirectory() as folder:
        test(Path(folder))
