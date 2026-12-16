"""Exercise two agents and a hub on loopback using the actual Linux binary."""

from contextlib import contextmanager
from http.client import HTTPConnection
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import secrets
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def api(addr, path, data=None):
    conn = HTTPConnection("127.0.0.1", addr, timeout=5)
    try:
        conn.request("POST" if data else "GET", "/api/v1/" + path,
                     json.dumps(data) if data else None,
                     {"Authorization": "Bearer " + admin,
                      "X-Requested-With": "XMLHttpRequest", "Content-Type": "application/json"})
        response = conn.getresponse()
        assert 200 <= response.status < 300, (path, response.status)
        return json.loads(response.read())
    finally:
        conn.close()


@contextmanager
def instance(name, **settings):
    addr = port()
    env = {k: v for k, v in os.environ.items() if not k.startswith("LANORY_")}
    env.update(LANORY_SERVER_HOST="127.0.0.1", LANORY_AUTH_TOKEN=admin, LANORY_AUTH_ENABLED="false",
               LANORY_DISCOVERY_ENABLED="false", LANORY_MONITORING_ENABLED="false",
               LANORY_LOG_LEVEL="error", SSL_CERT_FILE=str(root / "cert.pem"), **settings)
    args = [binary, "--db", str(root / (name + ".db")), "--port", str(addr)]
    with subprocess.Popen(args, env=env, cwd=root) as process:
        try:
            for _ in range(120):
                if process.poll() is not None:
                    raise RuntimeError("server failed to start")
                try:
                    api(addr, "health")
                    break
                except OSError:
                    time.sleep(0.1)
            else:
                raise TimeoutError("start")
            yield addr
        finally:
            process.terminate()
            process.wait(timeout=15)
            assert process.returncode == 0


class TLSProxy(BaseHTTPRequestHandler):
    def do_PUT(self):
        conn = HTTPConnection("127.0.0.1", hub, timeout=5)
        try:
            conn.request("PUT", self.path, self.rfile.read(int(self.headers["Content-Length"])),
                         dict(self.headers.items()))
            response = conn.getresponse()
            self.send_response(response.status)
            self.end_headers()
        finally:
            conn.close()


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("assertions must be enabled")
    binary = str(Path(sys.argv[1]).resolve())
    admin = secrets.token_hex(32)
    keys = {name: secrets.token_hex(32) for name in ("office", "lab")}
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                        "-keyout", "key.pem", "-out", "cert.pem", "-days", "1",
                        "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1"],
                       check=True, cwd=tmp, stderr=subprocess.DEVNULL)
        with instance("hub", LANORY_AGENT_KEYS=json.dumps(keys)) as hub, HTTPServer(("127.0.0.1", 0), TLSProxy) as proxy:
            tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            tls.load_cert_chain(root / "cert.pem", root / "key.pem")
            proxy.socket = tls.wrap_socket(proxy.socket, server_side=True)
            threading.Thread(target=proxy.serve_forever, daemon=True).start()
            for name, key in keys.items():
                with instance(name) as source:
                    api(source, "devices", {"name": name, "ipv4": "192.168.10.50"})
                with instance(name, LANORY_AGENT_HUB=f"https://127.0.0.1:{proxy.server_port}",
                              LANORY_AGENT_NAME=name, LANORY_AGENT_TOKEN=key):
                    for _ in range(100):
                        if any(r["name"] == name for r in api(hub, "topology/agents")):
                            break
                        time.sleep(0.1)
                    else:
                        raise TimeoutError(name)
            for vendor, table in {
                "tplink": "Client MAC,Client Name\n02-11-22-33-44-B7,Test",
                "asus": "MAC Address,Device Name\n02-11-22-33-44-B7,Test",
                "huawei": "HostMACAddress,HostName\n02-11-22-33-44-B7,Test",
                "snmp": ".1.3.6.1.2.1.17.4.3.1.2.2.17.34.51.68.183 = INTEGER: 2",
            }.items():
                result = api(hub, "adapters/read", {"vendor": vendor, "snapshot": table})
                assert result["requests"] == 0 and len(result["clients"]) == 1
            assert len(api(hub, "adapters")["reports"]) == 4
            proxy.shutdown()
        with instance("hub", LANORY_AGENT_KEYS=json.dumps(keys)) as hub:
            assert not api(hub, "adapters")["reports"]
            assert len(api(hub, "topology/agents")) == 2
            for name in keys:
                graph = api(hub, "topology/agents/" + name)
                assert [n["name"] for n in graph["nodes"] if n.get("address") == "192.168.10.50"] == [name]
            assert not api(hub, "devices")["devices"]
        print("Two HTTPS site reports persisted across restart with overlapping addresses and no local devices")
