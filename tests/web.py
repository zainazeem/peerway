"""Real HTTP traffic through two agents and an isolated DHT. Standard library only."""
import base64
import hashlib
import http.client
import http.server
import os
import socket
import subprocess
import tempfile
import threading
import urllib.parse
from pathlib import Path
from sessions import port, wait_for

block = os.urandom(64*1024)
chunks = 64
release = threading.Event()
started = threading.Event()


class App(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def do_POST(self):
        remaining = int(self.headers["Content-Length"])
        if self.path == "/duplex":
            self.send_response(200)
            self.send_header("Content-Length",str(remaining))
            self.end_headers()
            while remaining:
                data = self.rfile.read(min(65536,remaining))
                if not data:
                    return
                self.wfile.write(data)
                self.wfile.flush()
                remaining -= len(data)
            return
        digest = hashlib.sha256()
        while remaining:
            data = self.rfile.read(min(65536, remaining))
            if not data:
                return
            started.set()
            digest.update(data)
            remaining -= len(data)
        self.send_response(200)
        self.send_header("Content-Length","32")
        self.end_headers()
        self.wfile.write(digest.digest())

    def do_GET(self):
        target = f"127.0.0.1:{self.server.server_port}"
        assert self.headers["Host"] == target
        assert "X-Forwarded-Host" not in self.headers
        if self.path == "/ws":
            assert self.headers["Origin"] == "http://"+target
            assert self.headers["Upgrade"].lower() == "websocket"
            key = self.headers["Sec-WebSocket-Key"]+"258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
            self.send_response(101)
            self.send_header("Upgrade","websocket")
            self.send_header("Connection","Upgrade")
            self.send_header("Sec-WebSocket-Accept",base64.b64encode(hashlib.sha1(key.encode()).digest()).decode())
            self.end_headers()
            self.close_connection = True
            assert self.rfile.read(2) == bytes([129,130])
            mask = self.rfile.read(4)
            payload = bytes(b ^ mask[i] for i,b in enumerate(self.rfile.read(2)))
            self.wfile.write(bytes([129,2])+payload)
        elif self.path == "/events":
            self.send_response(200)
            self.send_header("Content-Type","text/event-stream")
            self.send_header("Connection","close")
            self.end_headers()
            self.wfile.write(b"data: first\n\n")
            self.wfile.flush()
            if release.wait(10):
                self.wfile.write(b"data: last\n\n")
            self.close_connection = True
        elif self.path == "/file":
            self.send_response(200)
            self.send_header("Content-Length",str(chunks*len(block)))
            self.end_headers()
            for _ in range(chunks):
                self.wfile.write(block)
        else:
            assert self.path == "/path%2Fpart?a=1&b=2"
            self.send_response(302)
            self.send_header("Location",f"http://{target}/login?next=%2F#next")
            self.send_header("Set-Cookie","id=abc; Domain=127.0.0.1; Path=/; HttpOnly")
            self.send_header("Content-Length","0")
            self.end_headers()


def test(folder):
    processes = []
    bootstrap = port(socket.SOCK_DGRAM)
    app = http.server.ThreadingHTTPServer(("127.0.0.1",0),App)
    threading.Thread(target=app.serve_forever,daemon=True).start()

    def cli(role, action, *args, data=None):
        return subprocess.check_output([f"bin/hybrid-{role}",action,*args,"--state",str(folder/role)],
                                       input=data,timeout=45).decode().strip()

    def start(name,*cmd):
        with (folder/name).open("a") as log:
            p = subprocess.Popen(cmd,stdout=log,stderr=log)
            processes.append(p)
        return p

    def expect(log, text):
        wait_for(lambda: text in (folder/log).read_text(), text)

    try:
        start("boot","node","-e",f'require("hyperdht").bootstrapper({bootstrap},"127.0.0.1",'
              '{host:"127.0.0.1"}).ready().then(()=>console.log("ready"))')
        expect("boot","ready")
        for role in ["host","client"]:
            start(role+".log",f"bin/hybrid-{role}","agent","--state",str(folder/role),
                  "--local","--dht-bootstrap",f"127.0.0.1:{bootstrap}")
        cli("host","service","add","--name","demo","--target",f"http://127.0.0.1:{app.server_port}")
        link = cli("host","invite","--service","demo","--host","Home Server","--route","test")
        expect("host.log","Invitation ready test")
        wait_for(lambda: (folder/"client"/"join.sock").is_socket(),"client agent unavailable")
        cli("client","join","--route","browser",data=link.encode())
        url = cli("client","url","--route","browser")
        origin = urllib.parse.urlsplit(url)
        assert origin.hostname.startswith("demo-on-home-server-") and origin.hostname.endswith(".localhost")
        legacy = origin.netloc.replace("demo-on-home-server-", "p-", 1)
        expect("client.log","HTTP ready browser")
        expect("host.log","DHT route announced test")

        def request(path, ip="127.0.0.1", **headers):
            conn = http.client.HTTPConnection(ip,origin.port,timeout=20)
            conn.request("GET",path,headers={"Host":origin.netloc,**headers})
            return conn.getresponse()

        assert request("/",Host="other.localhost").status==421
        assert request("/",Origin="https://other.invalid").status==403
        assert "Session ready" not in (folder/"client.log").read_text()
        r=request("/path%2Fpart?a=1&b=2",**{"X-Forwarded-Host":"ignored"})
        assert r.status==302 and r.getheader("Location")==url+"login?next=%2F#next", (r.status,r.getheader("Location"))
        assert r.getheader("Set-Cookie")=="id=abc; Path=/; HttpOnly"
        r.read()
        print("PASS generated Host, origin checks, redirects, cookie scope",flush=True)
        assert request("/",Host=legacy,Origin="http://"+origin.netloc).status==403
        assert request("/",Origin="http://"+legacy).status==403
        assert request("/",Host="wrong-"+origin.netloc).status==421
        r=request("/path%2Fpart?a=1&b=2",Host=legacy,Origin="http://"+legacy)
        assert r.status==302 and r.getheader("Location")=="http://"+legacy+"/login?next=%2F#next"
        r.read()
        print("PASS legacy bookmark and independent origin checks",flush=True)
        r=request("/events",ip="::1")
        assert r.readline()==b"data: first\n"
        release.set()
        assert b"data: last" in r.read()
        print("PASS live SSE over IPv6 loopback",flush=True)
        with socket.create_connection(("127.0.0.1",origin.port),timeout=12) as conn:
            conn.sendall((f"POST /duplex HTTP/1.1\r\nHost: {origin.netloc}\r\n"
                          f"Content-Length: {16*len(block)}\r\n\r\n").encode())
            conn.sendall(block)
            response = http.client.HTTPResponse(conn)
            response.begin()
            assert response.status==200
            for i in range(16):
                if i:
                    conn.sendall(block)
                assert response.read(len(block))==block
        print("PASS concurrent request and response streaming",flush=True)
        def body():
            yield block
            assert started.wait(5), "upload buffered"
            for _ in range(chunks-1):
                yield block
        c=http.client.HTTPConnection("127.0.0.1",origin.port,timeout=20)
        c.request("POST","/upload",body(),{"Host":origin.netloc,"Content-Length":str(len(block)*chunks)})
        assert c.getresponse().read()==hashlib.sha256(block*chunks).digest()
        c.close()
        assert request("/file").read()==block*chunks
        print("PASS streaming upload and download",flush=True)
        with socket.create_connection(("127.0.0.1",origin.port), timeout=12) as ws:
            key=base64.b64encode(os.urandom(16)).decode()
            ws.sendall((f"GET /ws HTTP/1.1\r\nHost: {origin.netloc}\r\nOrigin: {url[:-1]}\r\n"
                        f"Upgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: {key}\r\n"
                        "Sec-WebSocket-Version: 13\r\n\r\n").encode())
            f=ws.makefile("rb")
            assert f.readline().startswith(b"HTTP/1.1 101")
            http.client.parse_headers(f)
            mask=os.urandom(4)
            ws.sendall(bytes([129,130])+mask+bytes(b ^ mask[i] for i,b in enumerate(b"ok")))
            assert f.read(4)==bytes([129,2])+b"ok"
            f.close()
        assert (folder/"client.log").read_text().count("Session ready browser")==1
        print("PASS WebSocket echo and one reused Hysteria session")
    except BaseException:
        for p in folder.glob("*.log"):
            print(p.name,p.read_text()[-1600:])
        raise
    finally:
        release.set()
        for p in reversed(processes):
            if p.poll() is None:
                p.terminate()
                p.wait(timeout=7)
        app.shutdown()


if __name__=="__main__":
    with tempfile.TemporaryDirectory() as d:
        test(Path(d))
